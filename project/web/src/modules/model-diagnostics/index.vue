<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { AICOST_PRIMARY_SCOPE, XIAOXIAO_SCOPE } from '../../api/types'
import type { PricingUnit, UpstreamCatalogModel, UpstreamModelType, UpstreamOffering } from '../../api/types'
import type { CapabilitySaveStatus, CreateOperatorModelResult, NewOperatorModelSelection } from '../../api/model-templates'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { formatBusinessNumber } from '../../shared/business-number'
import { modelModeLabels as modeLabels, modeSummary } from '../../shared/model-catalog'
import { videoReferenceKind } from '../../shared/video-reference-fields.ts'
import { compareChannelPrices, displayPriceRate, listingPriceSummary, modelTestBlocker, priceFieldLabels, publicationBlocker, textListingPrice } from './pricing'
import ModelListingPrice from './ModelListingPrice.vue'
import ModelOperationsPage from './ModelOperationsPage.vue'
import ModelOperationsDialog from './ModelOperationsDialog.vue'
import AddChannelModelModal from './AddChannelModelModal.vue'
import ModelIcon from '../../components/ModelIcon.vue'
import ModelRowActions from './ModelRowActions.vue'
import TableAction from '../../components/TableAction.vue'
import ModelCapabilityDetails from './ModelCapabilityDetails.vue'
import ModelDescriptionPreview from './ModelDescriptionPreview.vue'
import { isPendingModel } from './model-picker'

const props = defineProps<{ state: WorkspaceState }>()
const addingChannelModel = ref(false)
const listingTab = ref<'published' | 'unpublished'>('published')
const isPrimaryOffering = (item: UpstreamOffering) => item.credential_scope === AICOST_PRIMARY_SCOPE || !item.credential_scope && item.public_model_id === item.model_id
const channelNames = ref(new Map<string, string>())
const xiaoxiaoMode = computed(() => props.state.upstreamConfiguredExits?.includes('xiaoxiao') ||
  props.state.upstreamSnapshot?.source_scope === XIAOXIAO_SCOPE || channelNames.value.has(XIAOXIAO_SCOPE) ||
  props.state.upstreamOfferings?.some(item => item.credential_scope === XIAOXIAO_SCOPE))
onMounted(async () => {
  try {
    const { items } = await props.state.api.upstreamChannels()
    channelNames.value = new Map(items.map(item => [item.credential_scope, item.name]))
  } catch { /* The stored scope still identifies the channel. */ }
})
function modelChannelName(offering?: UpstreamOffering) {
  if (!offering) return '未记录'
  if (isPrimaryOffering(offering)) return '历史渠道（已停用）'
  const scope = offering.credential_scope
  if (scope === XIAOXIAO_SCOPE) return channelNames.value.get(scope) || '笑笑'
  return scope ? channelNames.value.get(scope) || scope.replace(/^channel:/, '') : '未记录'
}
const additionalOfferings = computed(() => (props.state.upstreamOfferings ?? []).filter(item => item.status === 'published' && !isPrimaryOffering(item)))
const removedOfferings = reactive(new Set<string>())
const removingOfferings = reactive(new Set<string>())
const draftToRemove = ref<UpstreamOffering>()
const pendingOfferings = computed(() => (props.state.upstreamOfferings ?? []).filter(item => !removedOfferings.has(item.offering_id) && isPendingModel(item)))
const recentOffering = ref<UpstreamOffering>()
const pendingRows = computed(() => {
  const recent = recentOffering.value
  if (!recent || removedOfferings.has(recent.offering_id) || !isPendingModel(recent)) return pendingOfferings.value
  const current = props.state.upstreamOfferings?.find(item => item.offering_id === recent.offering_id)
  if (current && (isPendingModel(current) || !['draft', 'unpublished'].includes(current.status))) return pendingOfferings.value
  return [recent, ...pendingOfferings.value]
})
const savedConfiguration = ref('')
const savedConfigurationStatus = ref<CapabilitySaveStatus>()
async function removeDraft(item: UpstreamOffering) {
  if (!isPendingModel(item) || removedOfferings.has(item.offering_id) || removingOfferings.has(item.offering_id)) return
  removingOfferings.add(item.offering_id)
  props.state.clearMessages()
  try {
    await props.state.api.removeUpstreamDraft(item.offering_id)
    draftToRemove.value = undefined
    removedOfferings.add(item.offering_id)
    if (recentOffering.value?.offering_id === item.offering_id) recentOffering.value = undefined
    if (savedConfiguration.value === item.offering_id) savedConfiguration.value = ''
    await props.state.refreshUpstreamOfferings()
    props.state.success = '模型记录已从「未上架」移除。'
  } catch (error) { props.state.alert = props.state.explain(error) }
  finally { removingOfferings.delete(item.offering_id) }
}
const typeLabels = { text: '文本', image: '图片', video: '视频', other: '待确认' }
const modelTypes: UpstreamModelType[] = ['text', 'image', 'video', 'other']
const capabilities = { text: '文本', image_generation: '图片生成', image_edit: '图片编辑', video_generation: '视频生成' }
const units: Record<PricingUnit, string> = { request: '按次', image: '按张', second: '按秒', token: '按 Token', tiered: '动态计费' }

interface ModelRow {
  model_id: string
  offeringId?: string
  type: UpstreamModelType
  catalog?: UpstreamCatalogModel
  offerings: UpstreamOffering[]
}

const changeLabels = { added: '新增', changed: '改动', removed: '移除' }
const changeColors = { added: 'green', changed: 'blue', removed: 'volcano' }
function changeLabel(change: { kind: keyof typeof changeLabels; source_scope?: string; fields?: { field: string }[] }) {
  if (change.source_scope === XIAOXIAO_SCOPE && change.kind === 'removed') return '上游目录移除'
  if (change.source_scope !== XIAOXIAO_SCOPE || change.kind !== 'changed') return changeLabels[change.kind]
  const fields = new Set(change.fields?.map(item => item.field))
  const price = fields.has('pricing_cny')
  const parameters = fields.has('parameters') || fields.has('endpoint')
  if (price && fields.size === 1) return '报价变更'
  if (parameters && !price) return '参数变更'
  return '信息变更'
}
const catalogFieldLabels: Record<string, string> = {
  catalog_category: '模型分类', description: '模型说明', endpoint: '接口', parameters: '参数',
  pricing_cny: '上游目录报价',
  quota_type: '计费类型', billing_mode: '计费方式', billing_expr: '计费表达式', video_billing_unit: '视频计费单位',
  model_price: '模型基础价格', model_ratio: '模型倍率', group_ratios: '渠道倍率', group_model_prices: '渠道固定价',
  enable_groups: '上游声明渠道', completion_ratio: '输出倍率', cache_ratio: '缓存读取倍率', create_cache_ratio: '缓存写入倍率',
}
const numericCatalogFields = new Set(['model_price', 'model_ratio', 'group_ratios', 'group_model_prices', 'completion_ratio', 'cache_ratio', 'create_cache_ratio'])
function rawCatalogValue(value: unknown) {
  return value == null ? undefined : typeof value === 'string' ? value : JSON.stringify(value)
}
function displayCatalogValue(field: string, value: unknown): string {
  if (value == null || typeof value === 'number') return formatBusinessNumber(value)
  if (field === 'pricing_cny' && typeof value === 'object' && !Array.isArray(value)) {
    const price = value as { raw_price?: string; rates?: { tier: string; dimension: string; unit: string; rate: string; threshold?: string }[] }
    return [price.raw_price, ...(price.rates ?? []).map(rate =>
      [rate.tier, rate.dimension, rate.threshold, `¥${rate.rate}/${rate.unit}`].filter(Boolean).join(' · ')
    )].filter(Boolean).join('；') || '—'
  }
  if (!numericCatalogFields.has(field)) return rawCatalogValue(value) ?? '—'
  if (typeof value === 'string') return formatBusinessNumber(value)
  if (typeof value === 'object' && !Array.isArray(value)) {
    return Object.entries(value).map(([name, rate]) => `${name}：${displayCatalogValue(field, rate)}`).join('、') || '—'
  }
  return rawCatalogValue(value) ?? '—'
}
const operationsEditor = ref<{ modelId: string; modelType: UpstreamModelType; snapshotId?: string; importModelId?: string; catalogModel?: UpstreamCatalogModel; icon?: unknown; preferredMode?: ImageMode; newModel?: NewOperatorModelSelection; initialTab?: 'configuration' | 'price' } | null>(null)
const operationsBusy = ref(false)
const operationsPage = ref<InstanceType<typeof ModelOperationsPage>>()
const selectedOffering = ref<UpstreamOffering>()
function publicDescriptionSaved(id: string, description: string) {
  const current = props.state.upstreamOfferings?.find(item => item.offering_id === id)
  for (const item of [current, recentOffering.value, selectedOffering.value]) {
    if (item && item.offering_id === id) item.public_description = description
  }
  void props.state.refreshUpstreamOfferings()
}
function openChannelOperations(item: UpstreamOffering) {
  if (props.state.busy || item.status === 'retired') return
  props.state.clearMessages()
  selectedOffering.value = item
  const catalog = isPrimaryOffering(item) ? modelMetadata.value.get(item.model_id)?.catalog : undefined
  const modelType = item.capability === 'text' ? 'text' : item.capability === 'video_generation' ? 'video' : 'image'
  operationsEditor.value = { modelId: item.offering_id, modelType, initialTab: 'configuration', icon: catalog?.upstream_spec.icon,
    snapshotId: item.manual_source ? undefined : item.source_snapshot_id,
    importModelId: item.manual_source ? undefined : item.model_id }
}
function configureAddedModel(item: UpstreamOffering | NewOperatorModelSelection, catalogModel?: UpstreamCatalogModel, snapshotId?: string) {
  addingChannelModel.value = false
  if ('channel' in item) {
    props.state.clearMessages()
    selectedOffering.value = item.existingOffering
    operationsEditor.value = { modelId: item.modelId, modelType: item.modelType, snapshotId: item.snapshotId,
      icon: item.icon, newModel: item, initialTab: 'configuration' }
  } else {
    openChannelOperations(item)
    if (operationsEditor.value && catalogModel) Object.assign(operationsEditor.value, { catalogModel, snapshotId, importModelId: item.model_id })
  }
}
async function createdOperatorModel(result: CreateOperatorModelResult) {
  removedOfferings.delete(result.offering_id)
  operationsEditor.value = null
  listingTab.value = 'unpublished'
  await props.state.refreshUpstreamOfferings()
}
async function configurationSaved(status: CapabilitySaveStatus) {
  const id = operationsEditor.value?.modelId
  if (id) savedConfiguration.value = id
  savedConfigurationStatus.value = status
  const item = operationsOffering.value
  if (status === 'published') {
    if (item && recentOffering.value?.offering_id === item.offering_id) recentOffering.value = undefined
    listingTab.value = 'published'
  } else if (id && item && ['draft', 'unpublished'].includes(item.status)) {
    recentOffering.value = { ...item, current_configuration_revision: Math.max(1, item.current_configuration_revision ?? 0) }
    listingTab.value = 'unpublished'
  }
  await props.state.refreshUpstreamOfferings()
}
async function publishOffering(item: UpstreamOffering) {
  if (!await props.state.setUpstreamOfferingEnabled(item.offering_id, true)) return
  const current = props.state.upstreamOfferings?.find(row => row.offering_id === item.offering_id)
  if (current?.status !== 'published') return // Keep the current view if status could not be confirmed.
  if (recentOffering.value?.offering_id === item.offering_id) recentOffering.value = undefined
  operationsEditor.value = null
  selectedOffering.value = undefined
  listingTab.value = 'published'
  typeFilter.value = item.capability === 'text' ? 'text' : item.capability === 'video_generation' ? 'video' : 'image'
  imageModeFilter.value = 'all'
  videoModeFilter.value = 'all'
  search.value = ''
  tablePage.value = 1
}

async function unpublishOffering(item: UpstreamOffering) {
  if (!await props.state.setUpstreamOfferingEnabled(item.offering_id, false)) return
  const current = props.state.upstreamOfferings?.find(row => row.offering_id === item.offering_id)
  if (current && isPendingModel(current)) listingTab.value = 'unpublished'
}
function openOperations(row: ModelRow) {
  const item = officialOffering(row)
  if (!item || props.state.busy) return
  openChannelOperations(item)
  if (operationsEditor.value && row.type === 'image') {
    operationsEditor.value.preferredMode = typeFilter.value === 'image' && imageModeFilter.value !== 'all' ? imageModeFilter.value : 'text_to_image'
  }
}
const search = ref('')
const filterSize = 'small' as const
const typeFilter = ref<UpstreamModelType>('text')
type ImageMode = 'text_to_image' | 'image_to_image'
const imageModeFilter = ref<'all' | ImageMode>('all')
type VideoMode = 'text_to_video' | 'image_to_video' | 'video_to_video' | 'reference_to_video'
const videoModeFilter = ref<'all' | VideoMode>('all')
const tablePage = ref(1)
let tablePageTimer: ReturnType<typeof setTimeout> | undefined
function resetTablePage() {
  if (tablePageTimer) clearTimeout(tablePageTimer)
  tablePageTimer = setTimeout(() => {
    tablePage.value = 1
    tablePageTimer = undefined
  }, 0)
}
onBeforeUnmount(() => {
  if (tablePageTimer) clearTimeout(tablePageTimer)
})
watch([search, typeFilter, imageModeFilter, videoModeFilter], resetTablePage)

const primaryVisibility = ref<Set<string> | null>(null)
const visibilityState = ref<'loading' | 'ready' | 'failed'>('loading')
watch(() => [props.state.upstreamSnapshot?.id, props.state.upstreamSnapshot?.source_scope, props.state.modelImportsDisabled, props.state.upstreamHasPrimary, xiaoxiaoMode.value] as const, async ([, scope, disabled, hasPrimary, xiaoxiao], _, onCleanup) => {
  let current = true
  onCleanup(() => { current = false })
  primaryVisibility.value = null
  visibilityState.value = 'loading'
  if (xiaoxiao || disabled || hasPrimary === false || hasPrimary === null || scope && scope !== AICOST_PRIMARY_SCOPE) { visibilityState.value = 'ready'; return }
  try {
    const result = await props.state.api.upstreamModelVisibility()
    if (!current) return
    if (!Array.isArray(result.model_ids)) throw new Error('Invalid model list')
    primaryVisibility.value = new Set(result.model_ids.filter(id => typeof id === 'string' && id.length > 0))
    visibilityState.value = 'ready'
  } catch { if (current) visibilityState.value = 'failed' }
}, { immediate: true })

const modelMetadata = computed(() => {
  const metadata = new Map<string, { type: UpstreamModelType; catalog: UpstreamCatalogModel }>()
  if (props.state.upstreamSnapshot?.source_scope === XIAOXIAO_SCOPE) return metadata
  for (const type of modelTypes) {
    for (const item of props.state.upstreamCatalog?.[type] ?? []) {
      metadata.set(item.model_id, { type, catalog: item })
    }
  }
  return metadata
})
const modelRows = computed(() => {
  const rows = new Map<string, ModelRow>()
  for (const id of primaryVisibility.value ?? []) {
    rows.set(id, { model_id: id, type: 'other', ...modelMetadata.value.get(id), offerings: [] })
  }
  for (const offering of props.state.upstreamOfferings ?? []) {
    if (offering.status === 'published' && isPrimaryOffering(offering) && !rows.has(offering.model_id)) {
      const type = offering.capability === 'text' ? 'text' : offering.capability === 'video_generation' ? 'video' : 'image'
      rows.set(offering.model_id, { model_id: offering.model_id, type, ...modelMetadata.value.get(offering.model_id), offerings: [] })
    }
    rows.get(offering.model_id)?.offerings.push(offering)
  }
  return [...rows.values()]
})
const detailId = ref('')
const detailOfferingId = ref('')
const detailOffering = computed(() => pendingRows.value.find(item => item.offering_id === detailOfferingId.value)
  ?? props.state.upstreamOfferings?.find(item => item.offering_id === detailOfferingId.value))
const selectedRow = computed<ModelRow | undefined>(() => {
  const item = detailOffering.value
  if (item) {
    const type = item.capability === 'text' ? 'text' : item.capability === 'video_generation' ? 'video' : 'image'
    return { model_id: item.model_id, offeringId: item.offering_id, type, offerings: [item] }
  }
  return modelRows.value.find(row => row.model_id === detailId.value)
})
function closeDetails() { detailId.value = ''; detailOfferingId.value = '' }
const officialOffering = (row: ModelRow) => (row.offeringId ? row.offerings.find(item => item.offering_id === row.offeringId) : undefined)
  ?? row.offerings.find(item => item.model_id === row.model_id && isPrimaryOffering(item))
const detailIcon = computed(() => {
  const row = selectedRow.value
  if (!row) return undefined
  const offering = officialOffering(row)
  const catalog = row.catalog ?? (offering && isPrimaryOffering(offering) ? modelMetadata.value.get(offering.model_id)?.catalog : undefined)
  return { modelId: offering?.model_id ?? row.model_id, upstream: catalog?.upstream_spec.icon }
})
const operationsOffering = computed(() => {
  const selected = selectedOffering.value
  if (!operationsEditor.value || operationsEditor.value.newModel || !selected) return
  return props.state.upstreamOfferings?.find(item => item.offering_id === selected.offering_id) ?? selected
})
const operationsUpstreamDescription = computed(() => {
  if (operationsEditor.value?.newModel) return operationsEditor.value.newModel.upstreamDescription ?? ''
  const offering = operationsOffering.value
  const modelId = offering?.model_id ?? operationsEditor.value?.modelId
  const catalog = modelId && (!offering || isPrimaryOffering(offering)) ? modelMetadata.value.get(modelId)?.catalog : undefined
  return upstreamDescription(catalog, offering)
})
const rowState = (row: ModelRow) => {
  const official = officialOffering(row)
  return official ? offeringStatus(official) : props.state.upstreamOfferings == null ? '状态待确认' : '未上架'
}
function videoRouteModes(routes: UpstreamOffering['api'] = []) {
  const modes = new Set<VideoMode | 'video_upscale'>()
  for (const route of routes) {
    if (route.endpoint !== '/v1/videos') continue
    if (route.mode === 'video_upscale') {
      modes.add(route.mode)
      continue
    }
    const required = Object.values(route.video_uploads ?? {}).some(slot => slot.required)
    if (route.video_prompt !== 'disabled' && !required) modes.add('text_to_video')
    for (const [field, count] of Object.entries(route.media_inputs ?? {})) {
      if (count <= 0) continue
      switch (videoReferenceKind.get(field)) {
        case 'image': modes.add('image_to_video'); break
        case 'video': modes.add('video_to_video'); break
        case 'audio': modes.add('reference_to_video'); break
      }
    }
  }
  return [...modes]
}
const configuredModeSummary = (row: ModelRow) => modeSummary(row.type === 'video' && row.catalog?.configured_api?.length
  ? [...(row.catalog.configured_modes ?? []), ...videoRouteModes(row.catalog.configured_api)]
  : row.catalog?.configured_modes ?? row.catalog?.advertised_modes, capabilities[row.catalog?.capability as keyof typeof capabilities] ?? '待确认')
function rowModeSummary(row: ModelRow) {
  const published = officialOffering(row)
  const routes = published?.available ? published.api ?? [] : []
  if (!routes.length && published?.xiaoxiao_catalog_details?.endpoints.length) {
    const modes = published.xiaoxiao_catalog_details.endpoints.flatMap(endpoint => {
      if (endpoint.method !== 'POST') return []
      if (endpoint.path === '/v1/videos') return ['视频生成']
      if (endpoint.path === '/v1/images/generations') return ['图片生成']
      if (endpoint.path === '/v1/images/edits') return ['图片编辑']
      if (['/v1/chat/completions', '/v1/messages', '/v1/responses'].includes(endpoint.path)) return ['文本生成']
      return []
    })
    if (modes.length) return `上游支持：${[...new Set(modes)].join('、')}`
  }
  if (!routes.length) return `可配置：${configuredModeSummary(row)}`
  if ((row.type === 'video' || row.type === 'image') && published?.published_capability) {
    return `已公开：${modeSummary(published.published_capability.modes, '待确认')}`
  }
  const modes = new Set<string>(videoRouteModes(routes))
  for (const route of routes) {
    if (route.endpoint === '/v1/videos') continue
    if (route.endpoint === '/v1/images/edits' || (route.protocol === 'gemini_generate_content' && published?.capability === 'image_edit')) modes.add('image_to_image')
    else if (route.endpoint === '/v1/images/generations' || (route.protocol === 'gemini_generate_content' && published?.capability === 'image_generation')) modes.add('text_to_image')
    else if (published?.capability === 'text') modes.add('text')
  }
  return `已公开：${modeSummary([...modes], '待确认')}`
}
function modelModeTags(row: ModelRow) {
  const configured = new Set([...(row.catalog?.configured_modes ?? []), ...videoRouteModes(row.catalog?.configured_api)])
  return Array.from(new Set([...(row.catalog?.advertised_modes ?? []), ...configured]))
    .filter(mode => Object.hasOwn(modeLabels, mode))
    .map(mode => ({ mode, label: modeLabels[mode], configured: configured.has(mode) }))
}
function matchesImageMode(row: ModelRow, mode: ImageMode) {
  const offering = officialOffering(row)
  if (offering?.available && offering.published_capability) return offering.published_capability.modes.includes(mode)
  if (modelModeTags(row).some(tag => tag.mode === mode)) return true
  const capability = mode === 'text_to_image' ? 'image_generation' : 'image_edit'
  if (row.catalog?.advertised_modes?.length || row.catalog?.configured_modes?.length) return false
  return row.catalog?.capability === capability || row.offerings.some(item => item.capability === capability)
}
function matchesVideoMode(row: ModelRow, mode: VideoMode) {
  const offering = officialOffering(row)
  const modes = offering?.status === 'published' ?
    (offering.available ? offering.published_capability?.modes ?? videoRouteModes(offering.api) : []) : modelModeTags(row).map(tag => tag.mode)
  return modes
    .some(candidate => candidate === mode || (mode === 'video_to_video' && candidate === 'video_upscale'))
}
const xiaoxiaoPublishedRows = computed<ModelRow[]>(() => additionalOfferings.value
  .filter(item => item.credential_scope === XIAOXIAO_SCOPE)
  .map(item => ({
    model_id: item.model_id, offeringId: item.offering_id, offerings: [item],
    type: item.capability === 'text' ? 'text' : item.capability.startsWith('video_') ? 'video' : item.capability.startsWith('image_') ? 'image' : 'other',
  })))
const listingRows = computed(() => xiaoxiaoMode.value ? xiaoxiaoPublishedRows.value
  : modelRows.value.filter(row => officialOffering(row)?.status === 'published'))
const publishedCount = computed(() => listingRows.value.length + (xiaoxiaoMode.value ? 0 : additionalOfferings.value.length))
const categoryCounts = computed(() => {
  const counts: Record<UpstreamModelType, number> = { text: 0, image: 0, video: 0, other: 0 }
  for (const row of listingRows.value) counts[row.type]++
  return counts
})
const categoryOptions = computed(() => modelTypes.filter(type => type !== 'other' || categoryCounts.value[type] > 0 || typeFilter.value === type))
watch(categoryCounts, counts => {
  if (counts[typeFilter.value] !== 0) return
  const first = modelTypes.find(type => counts[type] > 0)
  if (first) typeFilter.value = first
}, { immediate: true })
const filteredRows = computed(() => {
  const term = search.value.trim().toLowerCase()
  const matches = listingRows.value.filter(row => row.type === typeFilter.value && (
    typeFilter.value !== 'image' || imageModeFilter.value === 'all' || matchesImageMode(row, imageModeFilter.value)
  ) && (
    typeFilter.value !== 'video' || videoModeFilter.value === 'all' || matchesVideoMode(row, videoModeFilter.value)
  ) && (
    row.model_id.toLowerCase().includes(term) || row.offerings.some(item =>
      item.call_name?.toLowerCase().includes(term) || item.display_name.toLowerCase().includes(term))
  ))
  return matches.sort((a, b) => Number(b.model_id.toLowerCase() === term) - Number(a.model_id.toLowerCase() === term))
})
const filteredChannelOfferings = computed(() => xiaoxiaoMode.value
  ? filteredRows.value.flatMap(row => row.offerings) : additionalOfferings.value)

function upstreamDescription(catalog?: UpstreamCatalogModel, offering?: UpstreamOffering) {
  const value = catalog?.upstream_spec.description
  return typeof value === 'string' && value.trim() ? value : offering?.upstream_description ?? ''
}
function channelLabel(group: string) { return group === 'default' ? '默认分组' : group }
const cnyPerUSD = computed(() => Number(props.state.upstreamCatalog?.cny_per_usd))
function displayComparedPrice(value?: string) {
  const formatted = formatBusinessNumber(value)
  return formatted === '—' ? formatted : `¥${formatted}`
}
const listingPrices = computed(() => new Map([...pendingRows.value, ...(props.state.upstreamOfferings ?? [])].map(item => [item.offering_id,
  { ...listingPriceSummary(item), textPrice: item.capability === 'text' ? textListingPrice(item) : undefined },
])))
function offeringStatus(offering: UpstreamOffering) {
  if (offering.status === 'published') return '已上架'
  if (offering.status === 'retired') return '已退役'
  return '未上架'
}
const closedChanges = reactive(new Set<string>())
// Show Xiaoxiao directory removals without changing platform listing state.
const pendingChanges = computed(() => (props.state.upstreamChanges?.changes ?? []).filter(change =>
  (xiaoxiaoMode.value ? change.source_scope === XIAOXIAO_SCOPE : change.source_scope !== XIAOXIAO_SCOPE) &&
  (change.kind !== 'removed' || change.source_scope === XIAOXIAO_SCOPE) && change.id && !closedChanges.has(change.id)))
const pendingSyncNotices = computed(() => (props.state.upstreamChanges?.sync_notices ?? []).filter(notice => !closedChanges.has(notice.id) && (!xiaoxiaoMode.value || notice.source_scope === XIAOXIAO_SCOPE)))
const observedModelIds = ref<string[] | null>(null)
const comparisonError = ref(false)
const idComparison = computed(() => {
  if (!observedModelIds.value || !props.state.upstreamOfferings) return null
  const local = new Set(props.state.upstreamOfferings.filter(o => o.credential_scope === XIAOXIAO_SCOPE && o.status !== 'retired').map(o => o.model_id))
  const upstream = new Set(observedModelIds.value)
  return { newIds: [...upstream].filter(id => !local.has(id)), missingIds: [...local].filter(id => !upstream.has(id)) }
})
async function loadIdComparison() {
  try {
    const result = await props.state.api.upstreamModelIDs()
    observedModelIds.value = result.model_ids
    comparisonError.value = false
  } catch {
    comparisonError.value = true
  }
}
onMounted(loadIdComparison)
const unreadCatalogNoticeCount = computed(() => pendingChanges.value.length + pendingSyncNotices.value.length
  + (idComparison.value ? Number(idComparison.value.newIds.length > 0 || idComparison.value.missingIds.length > 0) : 0))
const showUpdates = computed(() => !xiaoxiaoMode.value && props.state.upstreamHasPrimary !== null || unreadCatalogNoticeCount.value > 0)
const syncNoticeCopy = {
  sync_failed: { label: '目录同步失败', detail: '已保留上次有效目录；模型配置、售价和上下架状态不变。', color: 'volcano' },
  coverage_unverified: { label: '目录范围待核对', detail: '上游未能证明本次目录完整，已保留上次有效目录；未判定任何型号下架。', color: 'orange' },
  sync_recovered: { label: '目录同步恢复', detail: '已重新取得可用目录；该提醒不表示任何模型自动上架。', color: 'green' },
}
const updatesOpen = ref(false)
watch(updatesOpen, open => { if (open) void loadIdComparison() })
const changeSearch = ref('')
const changeError = ref('')
const changeRows = computed(() => {
  const searchTerm = changeSearch.value.trim().toLowerCase()
  return pendingChanges.value.filter(change => change.model_id.toLowerCase().includes(searchTerm)).map(change => {
    const priceChanges = compareChannelPrices(change.before_pricing, change.after_pricing)
    const latestPrices = change.current_pricing ? compareChannelPrices(change.after_pricing, change.current_pricing) : []
    const displayRates = (rates: typeof priceChanges) => rates.map(rate => ({ ...rate,
      before: displayPriceRate(rate.field, rate.before), after: displayPriceRate(rate.field, rate.after),
    }))
    return { ...change, source: change.source_scope === XIAOXIAO_SCOPE ? '笑笑' : 'AICost', priceChanges: displayRates(priceChanges), latestPrices: displayRates(latestPrices), icon: modelMetadata.value.get(change.model_id)?.catalog.upstream_spec.icon }
  })
})
const acknowledging = reactive(new Set<string>())
async function acknowledgeChange(id: string) {
  if (acknowledging.has(id)) return
  acknowledging.add(id)
  changeError.value = ''
  try {
    await props.state.api.acknowledgeModelChange(id)
    closedChanges.add(id)
  } catch (error) {
    changeError.value = props.state.explain(error)
  } finally {
    acknowledging.delete(id)
  }
}

</script>

<template>
  <div v-show="!operationsEditor" class="model-config">
    <DialogHost :open="!!(addingChannelModel)">
    <AddChannelModelModal v-if="addingChannelModel" :state="state" @close="addingChannelModel = false" @configure="configureAddedModel" />
    </DialogHost>
    <a-modal :open="!!draftToRemove" title="移除模型记录" ok-text="确认移除" cancel-text="取消"
      :ok-button-props="{ danger: true }" :confirm-loading="!!draftToRemove && removingOfferings.has(draftToRemove.offering_id)"
      :closable="!draftToRemove || !removingOfferings.has(draftToRemove.offering_id)" :mask-closable="false"
      @ok="draftToRemove && removeDraft(draftToRemove)" @cancel="draftToRemove && !removingOfferings.has(draftToRemove.offering_id) && (draftToRemove = undefined)">
       <p>将「{{ draftToRemove?.call_name || draftToRemove?.display_name }}」从未上架列表移除？当前配置会清除，同渠道同型号下次添加时需要重新配置。历史任务和账务不受影响。</p>
    </a-modal>
    <a-alert v-for="warning in state.modelCatalogWarnings" :key="warning" type="warning" show-icon :message="warning" />
    <a-modal :open="updatesOpen" centered title="更新提醒" width="min(760px, calc(100vw - 24px))" :footer="null" @cancel="updatesOpen = false">
      <section v-if="xiaoxiaoMode" class="catalog-change">
        <strong>笑笑模型 ID 对比</strong>
        <p v-if="comparisonError" class="muted">暂时无法读取模型 ID。</p>
        <template v-else-if="idComparison">
          <p>本地未配置（{{ idComparison.newIds.length }}） · {{ idComparison.newIds.join('、') || '无' }}</p>
          <p>上游未返回（{{ idComparison.missingIds.length }}） · {{ idComparison.missingIds.join('、') || '无' }}</p>
          <p class="muted">仅供核对，模型配置和价格保持不变。</p>
        </template>
        <p v-else class="muted">暂无可比较的模型 ID。</p>
      </section>
      <a-alert v-if="changeError" type="error" show-icon :message="changeError" />
      <ul v-if="pendingSyncNotices.length" class="catalog-changes catalog-sync-notices" aria-label="目录同步提醒">
        <li v-for="notice in pendingSyncNotices" :key="notice.id" class="catalog-change">
          <div class="change-actions">
            <a-button size="small" type="text" :aria-label="`标为已读：${syncNoticeCopy[notice.kind].label}`"
              :loading="acknowledging.has(notice.id)" @click="acknowledgeChange(notice.id)">标为已读</a-button>
          </div>
          <div class="catalog-sync-body">
            <div class="catalog-sync-summary">
              <a-tag :color="syncNoticeCopy[notice.kind].color">{{ syncNoticeCopy[notice.kind].label }}</a-tag>
              <strong>{{ notice.source_scope === AICOST_PRIMARY_SCOPE ? '历史渠道（已停用）' : channelNames.get(notice.source_scope) ?? notice.source_scope }}</strong>
              <time :datetime="notice.observed_at" class="muted">{{ state.formatTime(notice.observed_at) }}</time>
            </div>
            <p class="muted catalog-sync-detail">{{ syncNoticeCopy[notice.kind].detail }}</p>
          </div>
        </li>
      </ul>
      <a-input v-if="pendingChanges.length > 4 || changeSearch" v-model:value="changeSearch" allow-clear
        placeholder="搜索变更模型" aria-label="搜索变更模型" class="change-search" />
      <ul v-if="changeRows.length" class="catalog-changes">
        <li v-for="change in changeRows" :key="change.id" class="catalog-change">
          <div class="change-actions">
            <a-button v-if="change.id" size="small" type="text" :aria-label="`关闭 ${change.model_id} 的变更提醒`"
              :loading="acknowledging.has(change.id)" @click="acknowledgeChange(change.id)">标为已读</a-button>
          </div>
          <details class="change-details">
            <summary>
              <a-tag>{{ change.source }}</a-tag>
              <a-tag :color="changeColors[change.kind]">{{ changeLabel(change) }}</a-tag>
              <strong class="model-identity change-model">
                <ModelIcon :model-id="change.model_id" :upstream="change.icon" />
                <span class="model-id">{{ change.model_id }}</span>
              </strong>
              <time v-if="change.observed_at" :datetime="change.observed_at" class="muted">{{ state.formatTime(change.observed_at) }}</time>
            </summary>
            <div v-if="change.priceChanges.length || change.fields?.length" class="price-comparison" data-local-table-scroll>
              <table>
                <thead><tr><th>比较项</th><th>变更前</th><th>变更后</th></tr></thead>
                <tbody>
                  <tr v-for="rate in change.priceChanges" :key="JSON.stringify([rate.group, rate.field])" data-workspace-data-row>
                    <td>{{ channelLabel(rate.group) }} · {{ priceFieldLabels[rate.field] }}</td>
                    <td :title="rate.before">{{ displayComparedPrice(rate.before) }}</td><td :title="rate.after">{{ displayComparedPrice(rate.after) }}</td>
                  </tr>
                  <tr v-for="field in change.fields" :key="field.field" data-workspace-data-row>
                    <td>{{ catalogFieldLabels[field.field] ?? field.field }}</td>
                    <td :title="rawCatalogValue(field.before)">{{ displayCatalogValue(field.field, field.before) }}</td><td :title="rawCatalogValue(field.after)">{{ displayCatalogValue(field.field, field.after) }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <div v-if="change.latestPrices.length" class="price-comparison" data-local-table-scroll>
              <table>
                <thead><tr><th>渠道价格</th><th>新增时</th><th>当前报价</th></tr></thead>
                <tbody>
                  <tr v-for="rate in change.latestPrices" :key="JSON.stringify([rate.group, rate.field])" data-workspace-data-row>
                    <td>{{ channelLabel(rate.group) }} · {{ priceFieldLabels[rate.field] }}</td>
                     <td :title="rate.before">{{ displayComparedPrice(rate.before) }}</td><td :title="rate.after">{{ displayComparedPrice(rate.after) }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <p v-if="!change.priceChanges.length && !change.fields?.length && !change.latestPrices.length" class="muted">没有额外的变更明细。</p>
          </details>
        </li>
      </ul>
      <a-empty v-else-if="!pendingSyncNotices.length || pendingChanges.length" :description="pendingChanges.length ? '没有匹配的模型变更' : state.upstreamChanges == null && !state.modelImportsDisabled ? '暂未读取到更新提醒' : '暂无更新提醒'" />
    </a-modal>
    <a-card title="模型列表" class="model-card">
      <template #extra>
        <div class="model-header-actions">
           <a-button v-if="showUpdates" size="small" title="更新提醒" class="update-bell" :class="{ 'has-updates': unreadCatalogNoticeCount > 0 }" :aria-label="unreadCatalogNoticeCount ? `更新提醒，${formatBusinessNumber(unreadCatalogNoticeCount)} 条未读` : '更新提醒'" @click="updatesOpen = true">
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 8a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9M10 21h4" /></svg>
             <span v-if="unreadCatalogNoticeCount" class="update-count" aria-hidden="true">{{ unreadCatalogNoticeCount > 99 ? '99+' : formatBusinessNumber(unreadCatalogNoticeCount) }}</span>
          </a-button>
          <a-button type="primary" size="small" class="add-model-action" @click="addingChannelModel = true">添加模型</a-button>
        </div>
      </template>
      <a-tabs v-model:active-key="listingTab" aria-label="模型上架状态">
        <a-tab-pane key="published" :tab="`已上架 (${formatBusinessNumber(publishedCount)})`" />
        <a-tab-pane key="unpublished" :tab="`未上架 (${formatBusinessNumber(pendingRows.length)})`" />
      </a-tabs>
      <div :data-workspace-tab-content="listingTab">
        <div v-if="listingTab === 'published'" class="model-filters" data-workspace-reveal="filters">
          <a-radio-group v-model:value="typeFilter" aria-label="模型类别" :size="filterSize">
            <a-radio-button v-for="type in categoryOptions" :key="type" :value="type">{{ typeLabels[type] }} ({{ formatBusinessNumber(categoryCounts[type]) }})</a-radio-button>
          </a-radio-group>
          <a-input v-model:value="search" :size="filterSize" allow-clear placeholder="搜索模型" aria-label="搜索模型" />
          <a-radio-group v-if="typeFilter === 'image'" v-model:value="imageModeFilter" aria-label="图片模式" :size="filterSize">
            <a-radio-button value="all">全部</a-radio-button>
            <a-radio-button value="text_to_image">文生图</a-radio-button>
            <a-radio-button value="image_to_image">图生图</a-radio-button>
          </a-radio-group>
          <a-radio-group v-if="typeFilter === 'video'" v-model:value="videoModeFilter" aria-label="视频模式" :size="filterSize">
            <a-radio-button value="all">全部</a-radio-button>
            <a-radio-button value="text_to_video">文生视频</a-radio-button>
            <a-radio-button value="image_to_video">图生视频</a-radio-button>
            <a-radio-button value="video_to_video">视频生视频</a-radio-button>
          </a-radio-group>
        </div>
        <a-table v-if="listingTab === 'unpublished'" class="model-listing-table" :data-source="pendingRows" row-key="offering_id" size="small" :loading="state.busy" table-layout="fixed" :scroll="{ x: 802 }" :pagination="{ pageSize: 10, hideOnSinglePage: true, showSizeChanger: false }">
        <template #emptyText>{{ state.upstreamOfferings == null ? '暂未读取到上架状态' : '暂无已添加的未上架模型' }}</template>
        <a-table-column key="model" title="模型" :width="210">
          <template #default="{ record }">
            <div class="model-summary aligned-summary">
              <div class="model-name model-identity">
                <ModelIcon :model-id="record.model_id" :upstream="isPrimaryOffering(record) ? modelMetadata.get(record.model_id)?.catalog.upstream_spec.icon : undefined" />
                <span class="model-id">{{ record.call_name || record.display_name || record.model_id }}</span>
              </div>
              <div class="model-overview model-row-actions">
                 <a-tag :color="!publicationBlocker(record) ? 'gold' : undefined">{{ !publicationBlocker(record) ? '可上架' : record.credential_scope !== XIAOXIAO_SCOPE && record.price_ready === false ? '售价未就绪' : '暂不可上架' }}</a-tag>
                <a-popover v-if="publicationBlocker(record)" trigger="click" title="暂不可上架的原因">
                  <template #content><div class="pending-reason">{{ publicationBlocker(record) }}</div></template>
                  <TableAction label="查看原因" tone="view" />
                </a-popover>
                <TableAction label="查看能力" tone="view" @click="detailOfferingId = record.offering_id" />
              </div>
            </div>
          </template>
        </a-table-column>
        <a-table-column key="channel" title="渠道" :width="82"><template #default="{ record }">
          <span class="model-channel">{{ modelChannelName(record) }}</span>
        </template></a-table-column>
         <a-table-column key="price" title="价格" :width="175"><template #default="{ record }"><ModelListingPrice :price="listingPrices.get(record.offering_id)"
           :saved-markup="record.xiaoxiao_markup_percent" :provisional="record.xiaoxiao_provisional_price" /></template></a-table-column>
        <a-table-column key="actions" title="操作" fixed="right" :width="190"><template #default="{ record }">
          <ModelRowActions :model-name="record.display_name || record.model_id" :published="false" removable
            :publication-blocker="publicationBlocker(record)" :disabled="state.busy || removingOfferings.has(record.offering_id)"
            @toggle-listing="publishOffering(record)" @configure="openChannelOperations(record)" @remove="draftToRemove = record" />
        </template></a-table-column>
      </a-table>
      <template v-else>
         <a-table v-if="xiaoxiaoMode || additionalOfferings.length" class="model-listing-table" :data-source="filteredChannelOfferings" row-key="offering_id" :loading="state.busy" table-layout="fixed" :scroll="{ x: 972 }" :pagination="{ current: tablePage, pageSize: 10, hideOnSinglePage: true, showSizeChanger: false, onChange: (page: number) => { tablePage = page } }">
         <template #emptyText>{{ state.upstreamOfferings == null ? (state.busy ? '正在读取上架状态' : '未能读取上架状态，请刷新后重试') : '没有匹配的已上架模型' }}</template>
        <a-table-column key="channel-model" title="渠道模型" :width="210"><template #default="{ record }">
          <div class="model-summary aligned-summary">
            <div class="model-name model-identity">
              <ModelIcon :model-id="record.model_id" />
              <span class="model-id">{{ record.call_name || record.display_name || record.model_id }}</span>
            </div>
            <div class="model-overview model-row-actions"><a-tag :color="record.status === 'published' ? 'green' : undefined">{{ offeringStatus(record) }}</a-tag>
              <TableAction label="查看能力" tone="view" @click="detailOfferingId = record.offering_id" />
            </div>
          </div>
        </template></a-table-column>
        <a-table-column key="public-description" title="下游说明" :width="155"><template #default="{ record }"><ModelDescriptionPreview :text="record.public_description" empty="未填写" /></template></a-table-column>
        <a-table-column key="channel" title="渠道" :width="82"><template #default="{ record }">
          <span class="model-channel">{{ modelChannelName(record) }}</span>
        </template></a-table-column>
         <a-table-column key="price" title="价格" :width="175"><template #default="{ record }"><ModelListingPrice :price="listingPrices.get(record.offering_id)"
           :saved-markup="record.xiaoxiao_markup_percent" :provisional="record.xiaoxiao_provisional_price" /></template></a-table-column>
         <a-table-column key="channel-actions" title="操作" fixed="right" :width="144"><template #default="{ record }">
          <ModelRowActions :model-name="record.display_name || record.model_id" published :disabled="state.busy"
            @toggle-listing="unpublishOffering(record)" @configure="openChannelOperations(record)" />
        </template></a-table-column>
      </a-table>
      <a-alert v-if="!xiaoxiaoMode && visibilityState === 'failed'" type="error" show-icon message="当前无法读取主渠道模型列表，请刷新后重试。未用历史目录补充型号。" />
      <a-alert v-if="!xiaoxiaoMode && state.upstreamCatalog && cnyPerUSD !== 1" class="currency-warning" type="warning" show-icon message="当前服务未启用人民币 1:1 计费，暂不能保存新报价。" />
         <a-table v-if="!xiaoxiaoMode" :data-source="filteredRows" :pagination="{ current: tablePage, pageSize: 10, showSizeChanger: false, onChange: (page: number) => { tablePage = page } }" :loading="state.busy" row-key="model_id" class="model-table model-listing-table" table-layout="fixed" :scroll="{ x: 921 }">
        <template #emptyText>{{ state.upstreamOfferings == null ? (state.busy ? '正在读取上架状态' : '未能读取上架状态，请刷新后重试') : '没有匹配的已上架模型' }}</template>
        <a-table-column key="model" title="模型" fixed="left" width="var(--catalog-model-width)">
          <template #default="{ record }">
            <div class="model-summary">
              <div class="model-name model-identity">
                <ModelIcon :model-id="record.model_id" :upstream="record.catalog?.upstream_spec.icon" />
                <span class="model-id">{{ officialOffering(record)?.call_name || record.model_id }}</span>
              </div>
              <div class="model-overview model-row-actions">
                <span class="muted">{{ rowModeSummary(record) }}</span>
                <a-tag :color="rowState(record) === '已上架' ? 'green' : undefined">{{ rowState(record) }}</a-tag>
                <TableAction label="查看能力" tone="view" @click="detailId = record.model_id" />
              </div>
            </div>
          </template>
        </a-table-column>
        <a-table-column key="public-description" title="下游说明" :width="155">
          <template #default="{ record }">
            <ModelDescriptionPreview :text="officialOffering(record)?.public_description" empty="未填写" />
          </template>
        </a-table-column>
        <a-table-column key="channel" title="渠道" :width="82">
          <template #default="{ record }">
            <span class="model-channel">{{ modelChannelName(officialOffering(record)) }}</span>
          </template>
        </a-table-column>
        <a-table-column key="cost" title="价格" :width="190">
          <template #default="{ record }"><ModelListingPrice :price="listingPrices.get(officialOffering(record)?.offering_id ?? '')" /></template>
        </a-table-column>
        <a-table-column key="offerings" title="操作" fixed="right" :width="144">
          <template #default="{ record }">
            <template v-for="item in (record.offerings as UpstreamOffering[]).filter(item => isPrimaryOffering(item) && item.status === 'published')" :key="item.offering_id">
              <ModelRowActions :model-name="record.model_id" published :disabled="state.busy"
                @toggle-listing="unpublishOffering(item)" @configure="openOperations(record)" />
            </template>
          </template>
        </a-table-column>
      </a-table>
       </template>
      </div>
    </a-card>

    <a-drawer :open="!!selectedRow" title="模型能力详情" width="min(760px, 100vw)" @close="closeDetails">
      <template v-if="selectedRow">
        <h3 class="model-identity">
          <ModelIcon v-if="detailIcon" :model-id="detailIcon.modelId" :upstream="detailIcon.upstream" />
          <span class="model-id">{{ officialOffering(selectedRow)?.call_name || officialOffering(selectedRow)?.display_name || selectedRow.model_id }}</span>
        </h3>
        <a-descriptions v-if="officialOffering(selectedRow)" size="small" :column="1">
          <a-descriptions-item label="模型记录 ID"><code>{{ officialOffering(selectedRow)?.offering_id }}</code></a-descriptions-item>
          <a-descriptions-item label="上游模型 ID"><code>{{ officialOffering(selectedRow)?.model_id }}</code></a-descriptions-item>
          <a-descriptions-item label="渠道">{{ modelChannelName(officialOffering(selectedRow)) }}</a-descriptions-item>
        </a-descriptions>
        <p class="muted">{{ rowState(selectedRow) }}</p>
        <ModelCapabilityDetails :offering="officialOffering(selectedRow)" />
      </template>
    </a-drawer>

  </div>
  <ModelOperationsDialog :open="!!operationsEditor" :busy="operationsBusy" :title="operationsEditor?.newModel ? '添加模型配置' : '模型配置'"
    @close="operationsEditor = null">
    <ModelOperationsPage v-if="operationsEditor" ref="operationsPage" :key="operationsEditor.modelId" :state="state" v-bind="operationsEditor"
      :blocker="modelTestBlocker(operationsOffering)" :offering="operationsOffering" :upstream-description="operationsUpstreamDescription"
      @busy="operationsBusy = $event"
      @public-description-saved="publicDescriptionSaved"
      @configuration-saved="configurationSaved" @created="createdOperatorModel" @close="operationsEditor = null">
      <template #actions v-if="operationsEditor.modelId === savedConfiguration">
        <a-tag color="green">{{ savedConfigurationStatus === 'published' ? '配置已生效' : '配置已保存' }}</a-tag>
      </template>
    </ModelOperationsPage>
    <template #footer>
      <div class="operations-dialog-footer">
        <span v-if="operationsPage?.message" class="operations-dialog-message" role="status">{{ operationsPage.message }}</span>
        <span class="operations-dialog-price" aria-live="polite"><strong>价格汇总</strong> {{ operationsPage?.priceSummary || '暂无价格汇总' }}</span>
        <div class="operations-dialog-actions">
          <a-button :disabled="operationsBusy" @click="operationsEditor = null">关闭</a-button>
          <a-button type="primary" :loading="operationsBusy" :disabled="!operationsPage?.canSave" @click="operationsPage?.save()">保存配置</a-button>
        </div>
      </div>
    </template>
  </ModelOperationsDialog>
</template>

<style scoped>
.operations-dialog-footer { display:flex; align-items:center; justify-content:space-between; flex-wrap:wrap; gap:14px }
.operations-dialog-message { min-width:0; overflow-wrap:anywhere; text-align:start; flex:1 1 200px }
.operations-dialog-price { min-width:0; overflow-wrap:anywhere; margin-inline-start:auto; text-align:start }
.operations-dialog-actions { display:flex; flex-wrap:wrap; gap:8px; margin-inline-start:auto }
.model-config { display: grid; gap: 20px; min-width: 0; }
.model-card :deep(.ant-card-body) { padding: 24px; }
.model-card { min-width: 0; container: catalog-card / inline-size; }
.pending-reason { max-width: min(320px, calc(100vw - 50px)); overflow-wrap: anywhere; }
.model-header-actions { display: flex; align-items: center; gap: 8px; }
.model-header-actions .ant-btn { display: inline-flex; justify-content: center; align-items: center; }
.model-header-actions .add-model-action { padding-inline: 9px; }
.model-header-actions .update-bell { display: inline-flex; gap: 5px; min-width: 28px; padding-inline: 5px; color: var(--pro-muted); background: var(--pro-subtle); border-color: var(--pro-line); }
.update-bell svg { display: block; flex: none; }
.update-count { display: inline-grid; place-items: center; min-width: 18px; height: 17px; padding-inline: 4px; border-radius: 9px; color: #fff; background: #1d4f9c; font-size: 11px; font-weight: 700; line-height: 1; font-variant-numeric: tabular-nums; }
.update-bell.has-updates, .update-bell:hover { color: var(--pro-primary); background: var(--pro-tint); }
.model-filters { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; margin-bottom: 20px; }
.model-filters :deep(.ant-input-affix-wrapper) { width: min(240px, 100%); }
.catalog-changes { margin: 0; padding: 0 4px 0 0; list-style: none; max-height: min(55dvh, 400px); overflow: auto; overscroll-behavior: contain; }
.catalog-sync-notices { margin-block: 14px; }
.catalog-sync-body { grid-column: 1; grid-row: 1; min-width: 0; overflow-wrap: anywhere; }
.catalog-sync-summary { display: flex; flex-wrap: wrap; gap: 4px 8px; align-items: baseline; }
.catalog-sync-summary strong { min-width: 0; }
.catalog-sync-detail { margin-block: 8px 0; overflow-wrap: anywhere; }
.catalog-change { display: grid; align-items: start; grid-template-columns: minmax(0, 1fr) auto; column-gap: 10px; padding: 8px 0; }
.catalog-change + .catalog-change { border-top: 1px solid var(--pro-line); }
.change-details { grid-column: 1; grid-row: 1; margin-top: 2px; }
.change-actions { display: flex; gap: 4px; grid-column: 2; grid-row: 1; }
.change-search { margin-bottom: 8px; max-width: 320px; }
.change-blocker { margin: 6px 0 0; }
.model-identity { display: flex; align-items: center; gap: 8px; min-width: 0; }
.change-model { display: inline-flex; max-width: 100%; vertical-align: middle; margin-inline-end: 8px; }
.model-identity img { flex: none; object-fit: contain; }
.model-summary { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; min-width: 0; }
.model-summary > * { min-width: 0; max-width: 100%; }
.aligned-summary { display:grid; grid-template-columns:minmax(0, 1fr); justify-items:start; gap:6px }
.model-row-actions { justify-content:flex-start }
.model-id { min-width: 0; overflow-wrap: anywhere; white-space: normal; }
.model-overview { display: flex; flex-wrap: wrap; align-items: center; gap: 3px 8px; font-size: 12px; }
.model-overview :deep(.ant-tag) { margin: 0; }
.currency-warning { margin-bottom: 16px; }
.model-table { --catalog-model-width: 230px; }
.model-listing-table :deep(.ant-table-tbody > tr > td) { vertical-align: middle; }
.model-name, details { overflow-wrap: anywhere; }
.model-name { font-weight: 500; }
.model-channel { color: var(--pro-muted); font-size: 12px; line-height: 1.4; overflow-wrap: anywhere; }
details { margin-top: 4px; }
summary { cursor: pointer; color: var(--pro-primary); }
.price-comparison { overflow-x: auto; }
.price-comparison table { width: 100%; border-collapse: collapse; table-layout: fixed; }
.price-comparison th, .price-comparison td { padding: 6px 8px; text-align: left; vertical-align: top; border-bottom: 1px solid var(--pro-line); overflow-wrap: anywhere; }


@container catalog-card (max-width: 720px) {
  .model-table { --catalog-model-width: clamp(88px, 29cqw, 190px); }
}
@media (max-width: 640px) {
  .model-card :deep(.ant-card-body) { padding: 16px; }
}
</style>
