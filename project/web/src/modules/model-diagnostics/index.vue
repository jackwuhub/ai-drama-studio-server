<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { AICOST_PRIMARY_SCOPE } from '../../api/types'
import type { PricingUnit, UpstreamCatalogModel, UpstreamChannelPrice, UpstreamModelType, UpstreamOffering } from '../../api/types'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { modelModeLabels as modeLabels, modeSummary, protocolLabels, protocolSummary } from '../../shared/model-catalog'
import { channelRate, compareChannelPrices, lowestPricedChannel, modelTestBlocker, priceEditBlocker, priceFields, pricedChannels, publicationBlocker, validMarkup, type PriceField } from './pricing'
import OperatorModelTestModal from './OperatorModelTestModal.vue'
import CapabilityTemplateModal from './CapabilityTemplateModal.vue'
import TieredPricePreview from './TieredPricePreview.vue'
import ModelIcon from '../../components/ModelIcon.vue'

const props = defineProps<{ state: WorkspaceState }>()
const typeLabels = { text: '文本', image: '图片', video: '视频', other: '待确认', unsupported: '暂不支持' }
type ModelCategory = UpstreamModelType | 'unsupported'
const modelTypes: UpstreamModelType[] = ['text', 'image', 'video', 'other']
const modelCategories: ModelCategory[] = [...modelTypes, 'unsupported']
const capabilities = { text: '文本', image_generation: '图片生成', image_edit: '图片编辑', video_generation: '视频生成' }
const units: Record<PricingUnit, string> = { request: '按次', image: '按张', second: '按秒', token: '按 Token', tiered: '动态计费' }

interface ModelRow {
  model_id: string
  type: UpstreamModelType
  catalog?: UpstreamCatalogModel
  offerings: UpstreamOffering[]
}

const changeLabels = { added: '新增', changed: '改动', removed: '移除' }
const changeColors = { added: 'green', changed: 'blue', removed: 'volcano' }
const catalogFieldLabels: Record<string, string> = {
  quota_type: '计费类型', billing_mode: '计费方式', billing_expr: '计费表达式', video_billing_unit: '视频计费单位',
  model_price: '模型基础价格', model_ratio: '模型倍率', group_ratios: '渠道倍率', group_model_prices: '渠道固定价',
  enable_groups: '上游声明渠道', completion_ratio: '输出倍率', cache_ratio: '缓存读取倍率', create_cache_ratio: '缓存写入倍率',
}
function displayCatalogValue(value: unknown) {
  if (value == null) return '—'
  return typeof value === 'string' ? value : JSON.stringify(value)
}
const capabilityEditor = ref<string | null>(null)
const search = ref('')
const typeFilter = ref<ModelCategory>('text')
const listingFilter = ref<'all' | 'published' | 'unpublished'>('all')
type ImageMode = 'text_to_image' | 'image_to_image'
const imageModeFilter = ref<'all' | ImageMode>('all')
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
watch(() => props.state.upstreamOfferings, offerings => {
  if (offerings == null) listingFilter.value = 'all'
}, { flush: 'post' })
watch([search, typeFilter, listingFilter, imageModeFilter], resetTablePage)
const priceEditor = ref<{
  row: ModelRow
  snapshotId: string
  publicId: string
  capability: string
  expectedVersion: number
  previousUnit?: PricingUnit
  unit: PricingUnit
  markupPercent: string
  mediaInputTransport: '' | 'multipart' | 'url'
} | null>(null)
const savedPrice = ref<{ offering: UpstreamOffering; reason: string } | null>(null)
const editorMarkup = computed(() => priceEditor.value?.markupPercent.trim() ?? '')
const editorMarkupValid = computed(() => validMarkup(editorMarkup.value))
const editorPrices = computed(() => {
  const editor = priceEditor.value
  if (!editor) return []
  const factor = editorMarkupValid.value ? 1 + Number(editorMarkup.value) / 100 : undefined
  return channelPrices(editor.row).flatMap(channel =>
    channelRates(channel, editor.unit, factor).map(rate => ({ channel: channel.group, ...rate })),
  )
})

const primaryVisibility = ref<Set<string> | null>(null)
const visibilityState = ref<'loading' | 'ready' | 'failed'>('loading')
watch(() => [props.state.upstreamSnapshot?.id, props.state.upstreamSnapshot?.source_scope] as const, async ([, scope], _, onCleanup) => {
  let current = true
  onCleanup(() => { current = false })
  primaryVisibility.value = null
  visibilityState.value = 'loading'
  if (scope && scope !== AICOST_PRIMARY_SCOPE) return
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
    rows.get(offering.model_id)?.offerings.push(offering)
  }
  return [...rows.values()]
})
const detailId = ref('')
const selectedRow = computed(() => modelRows.value.find(row => row.model_id === detailId.value))
const officialOffering = (row: ModelRow) => row.offerings.find(item => item.public_model_id === row.model_id)
const rowState = (row: ModelRow) => {
  const official = officialOffering(row)
  return official ? offeringStatus(official) : props.state.upstreamOfferings == null ? '状态待确认' : '未上架'
}
const configuredModeSummary = (row: ModelRow) => modeSummary(row.catalog?.configured_modes ?? row.catalog?.advertised_modes, capabilities[row.catalog?.capability as keyof typeof capabilities] ?? '待确认')
function rowModeSummary(row: ModelRow) {
  const published = officialOffering(row)
  const routes = published?.available ? published.api ?? [] : []
  if (!routes.length) return `可配置：${configuredModeSummary(row)}`
  const modes = new Set<string>()
  for (const route of routes) {
    if (route.endpoint === '/v1/videos') {
      modes.add('text_to_video')
      if (['image', 'images', 'reference_images', 'start_frame', 'end_frame'].some(field => (route.media_inputs?.[field] ?? 0) > 0)) modes.add('image_to_video')
    } else if (route.endpoint === '/v1/images/edits' || (route.protocol === 'gemini_generate_content' && published?.capability === 'image_edit')) modes.add('image_to_image')
    else if (route.endpoint === '/v1/images/generations' || (route.protocol === 'gemini_generate_content' && published?.capability === 'image_generation')) modes.add('text_to_image')
    else if (published?.capability === 'text') modes.add('text')
  }
  return `已公开：${modeSummary([...modes], '待确认')}`
}
function supportReason(row?: ModelRow) {
  if (!row) return ''
  if (!row.catalog && primaryVisibility.value?.has(row.model_id)) {
    return '凭据可以看到这个型号，但还没拿到它的价格和调用资料，暂时不能上架。'
  }
  return row.catalog?.support_issue?.trim() ?? ''
}
function modelModeTags(row: ModelRow) {
  const configured = new Set(row.catalog?.configured_modes ?? [])
  return Array.from(new Set([...(row.catalog?.advertised_modes ?? []), ...configured]))
    .filter(mode => Object.hasOwn(modeLabels, mode))
    .map(mode => ({ mode, label: modeLabels[mode], configured: configured.has(mode) }))
}
function matchesImageMode(row: ModelRow, mode: ImageMode) {
  if (modelModeTags(row).some(tag => tag.mode === mode)) return true
  const capability = mode === 'text_to_image' ? 'image_generation' : 'image_edit'
  if (row.catalog?.advertised_modes?.length || row.catalog?.configured_modes?.length) return false
  return row.catalog?.capability === capability || row.offerings.some(item => item.capability === capability)
}
function inCategory(row: ModelRow, category: ModelCategory) {
  if (category === 'unsupported') return !!supportReason(row) || modelModeTags(row).some(tag => !tag.configured)
  return row.type === category && !(category === 'other' && supportReason(row))
}
const savedCatalogModel = computed(() => modelRows.value.find(row => row.model_id === savedPrice.value?.offering.model_id)?.catalog)
const categoryCounts = computed(() => {
  const counts: Record<ModelCategory, number> = { text: 0, image: 0, video: 0, other: 0, unsupported: 0 }
  for (const row of modelRows.value) {
    if (inCategory(row, row.type)) counts[row.type]++
    if (inCategory(row, 'unsupported')) counts.unsupported++
  }
  return counts
})
const categoryOptions = computed(() => modelCategories.filter(type => type !== 'other' || categoryCounts.value[type] > 0))
watch(categoryCounts, counts => {
  if (visibilityState.value !== 'ready' || counts[typeFilter.value] !== 0) return
  const first = modelTypes.find(type => counts[type] > 0)
  if (first) typeFilter.value = first
}, { immediate: true })
const filteredRows = computed(() => {
  const term = search.value.trim().toLowerCase()
  const matches = modelRows.value.filter(row => inCategory(row, typeFilter.value) && (
    listingFilter.value === 'all' || (officialOffering(row)?.status === 'published') === (listingFilter.value === 'published')
  ) && (
    typeFilter.value !== 'image' || imageModeFilter.value === 'all' || matchesImageMode(row, imageModeFilter.value)
  ) && (
    row.model_id.toLowerCase().includes(term) || row.offerings.some(item =>
      item.public_model_id.toLowerCase().includes(term) || item.display_name.toLowerCase().includes(term))
  ))
  return matches.sort((a, b) => Number(b.model_id.toLowerCase() === term) - Number(a.model_id.toLowerCase() === term))
})

const statisticsByModel = computed(() => new Map(
  props.state.upstreamModelStatistics?.models.map(item => [item.model_name, item]),
))
const connectivityTitle = computed(() => {
  const minutes = props.state.upstreamModelStatistics?.window_minutes
  if (!minutes) return 'AICost 连通率'
  const window = minutes % 60 === 0 ? `${minutes / 60} 小时` : `${minutes} 分钟`
  return `AICost 连通率（${window}）`
})
function connectivity(row: ModelRow) {
  const item = statisticsByModel.value.get(row.model_id)
  const rate = item?.success_rate
  return item?.success_rate_available === true && typeof rate === 'number' && rate >= 0 && rate <= 100
    ? rate : undefined
}
const connectivityColor = (rate: number) => rate >= 95 ? 'var(--pro-good)' : rate >= 75 ? 'var(--pro-warning-text)' : 'var(--pro-danger)'
const priceDimensions: Record<PriceField, string> = {
  per_request: '次', per_image: '张', per_second: '秒',
  per_1000_uncached_input: '千 Token（未缓存输入）', per_1000_output: '千 Token（输出）',
  per_1000_cache_read: '千 Token（缓存读取）', per_1000_cache_write: '千 Token（缓存写入）',
}
const shortDimensions: Record<PriceField, string> = {
  per_request: '/次', per_image: '/张', per_second: '/秒',
  per_1000_uncached_input: '输入', per_1000_output: '输出', per_1000_cache_read: '缓存读', per_1000_cache_write: '缓存写',
}
function description(row: ModelRow) {
  const value = row.catalog?.upstream_spec.description
  return typeof value === 'string' && value.trim() ? value : ''
}
function channelPrices(row: ModelRow) {
  return pricedChannels(row.catalog)
}
function isTiered(model?: UpstreamCatalogModel) {
  return model?.billing_unit === 'tiered' || model?.upstream_spec.billing_mode === 'tiered_expr'
}
function channelLabel(group: string) { return group === 'default' ? '默认分组' : group }
const previewNumber = new Intl.NumberFormat('zh-CN', { useGrouping: false, maximumFractionDigits: 12 })
const cnyPerUSD = computed(() => Number(props.state.upstreamCatalog?.cny_per_usd))
function formatAmount(value: number) {
  return value > 0 && value < 1e-12 ? value.toExponential(5) : previewNumber.format(value)
}
function displayYuan(value: number | undefined) {
  if (value === undefined || !Number.isFinite(value)) return '—'
  return `¥${formatAmount(value)}`
}
function displayComparedPrice(value?: string, other?: string) {
  if (value === undefined) return '—'
  const formatted = displayYuan(Number(value))
  return other !== undefined && other !== value && formatted === displayYuan(Number(other))
    ? `¥${value}` : formatted
}
function channelRates(channel: UpstreamChannelPrice, unit: PricingUnit, factor?: number) {
  return (priceFields[unit] ?? []).flatMap(field => {
    const upstream = channelRate(channel, field)
    return upstream === undefined ? [] : [{ field, upstream: displayYuan(upstream), marked: displayYuan(factor === undefined ? undefined : upstream * factor) }]
  })
}
const catalogPricing = computed(() => Object.fromEntries(modelRows.value.map(row => {
  const unit = row.catalog?.billing_unit
  const channels = channelPrices(row)
  const lowest = channels.find(channel => channel.group === row.catalog?.lowest_group) ?? lowestPricedChannel(row.catalog)
  const summary = unit && lowest ? channelRates(lowest, unit).slice(0, unit === 'token' ? 2 : 1) : []
  return [row.model_id, {
    unit,
    channels: unit ? channels.map(channel => ({ group: channel.group, rates: channelRates(channel, unit) })) : [],
    lowestGroup: lowest ? channelLabel(lowest.group) : '',
    summary,
  }] as const
})))
function executionGroup(offering: UpstreamOffering) {
  return offering.execution_group || (!offering.price_multiplier ? offering.fixed_group : undefined)
}
function offeringStatus(offering: UpstreamOffering) {
  if (offering.status === 'published') return offering.available ? '已上架' : '已上架 · 调用异常'
  if (offering.status === 'retired') return '已退役'
  return '未上架'
}
function hasDefaultOffering(row: ModelRow) {
  return row.offerings.some(item => item.public_model_id === row.model_id)
}
function editBlocker(row: ModelRow, offering?: UpstreamOffering) {
  if (!primaryVisibility.value?.has(row.model_id) || (offering && offering.public_model_id !== row.model_id)) return '只允许配置 AICost 当前列表返回的原始型号。'
  const reason = supportReason(row)
  if (reason && !row.catalog?.ledger_only_available) return reason
  if (!offering && row.catalog?.catalog_category_override) return '此型号仅调整目录分类，调用协议尚未确认。'
  if (!offering && hasDefaultOffering(row)) return '该模型已有平台配置，可在型号行中查看售价。'
  return priceEditBlocker(props.state.upstreamSnapshot?.source_scope === AICOST_PRIMARY_SCOPE,
    props.state.upstreamOfferings, row.catalog, offering?.public_model_id ?? row.model_id, offering)
}
function openEditor(row: ModelRow, offering?: UpstreamOffering) {
  const unit = row.catalog?.billing_unit ?? (row.catalog?.ledger_only_available ? 'tiered' : undefined)
  const capability = offering?.capability ?? row.catalog?.capability
  const snapshot = props.state.upstreamSnapshot
  if (props.state.busy) return
  const publicId = row.model_id
  const reason = editBlocker(row, offering)
  if (!unit || !capability || !snapshot || reason) {
    if (offering) savedPrice.value = { offering, reason }
    return
  }
  const savedUnit = offering?.pricing_rule?.unit
  props.state.clearMessages()
  priceEditor.value = {
    row, snapshotId: snapshot.id,
    publicId,
    capability,
    expectedVersion: offering?.version ?? 0,
    previousUnit: savedUnit !== unit ? savedUnit : undefined,
    unit,
    markupPercent: offering?.aicost_billing?.markup_percent ?? '',
    mediaInputTransport: '',
  }
}
const closedChanges = reactive(new Set<string>())
const pendingChanges = computed(() => (props.state.upstreamChanges?.changes ?? []).filter(change => change.id && !closedChanges.has(change.id)))
const changeSearch = ref('')
const changeRows = computed(() => {
  const rows = new Map(modelRows.value.map(row => [row.model_id, row]))
  const searchTerm = changeSearch.value.trim().toLowerCase()
  return pendingChanges.value.filter(change => change.model_id.toLowerCase().includes(searchTerm)).map(change => {
    const row = rows.get(change.model_id)
    let reason = ''
    if (change.kind === 'added') {
      reason = !row || (change.snapshot_id && change.snapshot_id !== props.state.upstreamSnapshot?.id)
        ? '目录更新中，请刷新后再加入' : editBlocker(row)
    }
    const priceChanges = compareChannelPrices(change.before_pricing, change.after_pricing)
    const latestPrices = change.current_pricing ? compareChannelPrices(change.after_pricing, change.current_pricing) : []
    return { ...change, reason, priceChanges, latestPrices, icon: modelMetadata.value.get(change.model_id)?.catalog.upstream_spec.icon }
  })
})
const acknowledging = reactive(new Set<string>())
async function acknowledgeChange(id: string) {
  if (acknowledging.has(id)) return
  acknowledging.add(id)
  props.state.clearMessages()
  try {
    await props.state.api.acknowledgeModelChange(id)
    closedChanges.add(id)
  } catch (error) {
    props.state.alert = props.state.explain(error)
  } finally {
    acknowledging.delete(id)
  }
}
function addModel(id: string, snapshot?: string) {
  const model = modelRows.value.find(row => row.model_id === id)
  if (!model) return
  props.state.clearMessages()
  if (snapshot && snapshot !== props.state.upstreamSnapshot?.id) {
    props.state.alert = '上游目录已更新，请重新进入模型配置后再加入。'
    return
  }
  const reason = editBlocker(model)
  if (reason) props.state.alert = reason
  else openEditor(model)
}

async function savePrice() {
  const editor = priceEditor.value
  if (!editor || props.state.busy || !editorMarkupValid.value || cnyPerUSD.value !== 1) return
  props.state.clearMessages()
  const offerings = props.state.upstreamOfferings
  const current = offerings?.find(item => item.public_model_id === editor.publicId)
  if (!offerings || !primaryVisibility.value?.has(editor.publicId) || props.state.upstreamSnapshot?.id !== editor.snapshotId || (current?.version ?? 0) !== editor.expectedVersion ||
    (current && !['draft', 'unpublished'].includes(current.status))) {
    props.state.alert = '目录或报价状态已更新，请重新打开售价配置。'
    return
  }
  const reason = supportReason(modelRows.value.find(row => row.model_id === editor.row.model_id))
  if (reason && !editor.row.catalog?.ledger_only_available) {
    props.state.alert = reason
    return
  }
  await props.state.saveUpstreamPriceDraft(editor.publicId, {
    snapshot_id: editor.snapshotId, model_id: editor.row.model_id, expected_version: editor.expectedVersion,
    capability: editor.capability, markup_percent: editorMarkup.value, ledger_only: editor.row.catalog?.ledger_only_available || undefined,
    media_input_transport: editor.mediaInputTransport || undefined,
  })
  priceEditor.value = null
}

const testEditor = ref<{ modelId: string; icon?: unknown; blocker: string; preferredMode?: ImageMode } | null>(null)
function hasCatalogImageTest(row: ModelRow) {
  return row.type === 'image' && !!row.catalog
}
function enableBlocker(row: ModelRow | undefined, offering: UpstreamOffering) {
  if (!row || !primaryVisibility.value?.has(row.model_id) || offering.public_model_id !== row.model_id) return 'AICost 当前列表未返回该公开型号。'
  return (row.catalog?.ledger_only_available ? '' : supportReason(row)) || publicationBlocker(offering)
}
async function enableOffering(offering: UpstreamOffering) {
  if (props.state.busy) return
  const row = modelRows.value.find(item => item.model_id === offering.model_id)
  const current = row?.offerings.find(item => item.offering_id === offering.offering_id)
  if (!current || !['draft', 'unpublished'].includes(current.status)) return
  props.state.clearMessages()
  const reason = enableBlocker(row, current)
  if (reason) props.state.alert = reason
  else await props.state.setUpstreamOfferingEnabled(current.offering_id, true)
}
function openTest(offering: UpstreamOffering) {
  if (props.state.busy) return
  props.state.clearMessages()
  testEditor.value = {
    modelId: offering.public_model_id, icon: modelMetadata.value.get(offering.model_id)?.catalog.upstream_spec.icon,
    blocker: modelTestBlocker(offering),
  }
}
function openImageTest(row: ModelRow) {
  if (props.state.busy || !hasCatalogImageTest(row)) return
  props.state.clearMessages()
  const preferredMode = typeFilter.value === 'image' && imageModeFilter.value !== 'all' ? imageModeFilter.value : 'text_to_image'
  testEditor.value = { modelId: row.model_id, icon: row.catalog?.upstream_spec.icon, blocker: '', preferredMode }
}
</script>

<template>
  <div class="model-config">
    <a-alert v-for="warning in state.modelCatalogWarnings" :key="warning" type="warning" show-icon :message="warning" />
    <a-card v-if="pendingChanges.length" title="AICost 变更提醒" size="small" class="model-card">
      <template #extra>{{ pendingChanges.length }} 条</template>
      <a-input v-if="pendingChanges.length > 4 || changeSearch" v-model:value="changeSearch" allow-clear
        placeholder="搜索变更模型" aria-label="搜索变更模型" class="change-search" />
      <ul v-if="changeRows.length" class="catalog-changes">
        <li v-for="change in changeRows" :key="change.id" class="catalog-change">
          <div class="change-actions">
            <a-button v-if="change.kind === 'added'" size="small" :disabled="state.busy || !!change.reason"
              :title="change.reason || undefined" @click="addModel(change.model_id, change.snapshot_id)">加入</a-button>
            <a-button v-if="change.id" size="small" type="text" :aria-label="`关闭 ${change.model_id} 的变更提醒`"
              :loading="acknowledging.has(change.id)" @click="acknowledgeChange(change.id)">关闭</a-button>
          </div>
          <details class="change-details">
            <summary>
              <a-tag :color="changeColors[change.kind]">{{ changeLabels[change.kind] }}</a-tag>
              <strong class="model-identity change-model">
                <ModelIcon :model-id="change.model_id" :upstream="change.icon" />
                <span class="model-id">{{ change.model_id }}</span>
              </strong>
              <time v-if="change.observed_at" :datetime="change.observed_at" class="muted">{{ state.formatTime(change.observed_at) }}</time>
              <span v-if="change.priceChanges[0]" class="change-price-preview muted">
                {{ channelLabel(change.priceChanges[0].group) }} · {{ priceDimensions[change.priceChanges[0].field] }}
                 {{ displayComparedPrice(change.priceChanges[0].before, change.priceChanges[0].after) }} → {{ displayComparedPrice(change.priceChanges[0].after, change.priceChanges[0].before) }}
                <template v-if="change.priceChanges.length > 1">（共 {{ change.priceChanges.length }} 项）</template>
              </span>
              <span v-else class="change-price-preview muted">{{ change.fields?.length ? '查看字段比对' : '暂无可核对的价格' }}</span>
            </summary>
            <div v-if="change.priceChanges.length || change.fields?.length" class="price-comparison">
              <table>
                <thead><tr><th>比较项</th><th>变更前</th><th>变更后</th></tr></thead>
                <tbody>
                  <tr v-for="rate in change.priceChanges" :key="JSON.stringify([rate.group, rate.field])">
                    <td>{{ channelLabel(rate.group) }} · {{ priceDimensions[rate.field] }}</td>
                     <td>{{ displayComparedPrice(rate.before, rate.after) }}</td><td>{{ displayComparedPrice(rate.after, rate.before) }}</td>
                  </tr>
                  <tr v-for="field in change.fields" :key="field.field">
                    <td>{{ catalogFieldLabels[field.field] ?? field.field }}</td>
                    <td>{{ displayCatalogValue(field.before) }}</td><td>{{ displayCatalogValue(field.after) }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <div v-if="change.latestPrices.length" class="price-comparison">
              <table>
                <thead><tr><th>渠道价格</th><th>新增时</th><th>当前报价</th></tr></thead>
                <tbody>
                  <tr v-for="rate in change.latestPrices" :key="JSON.stringify([rate.group, rate.field])">
                    <td>{{ channelLabel(rate.group) }} · {{ priceDimensions[rate.field] }}</td>
                    <td>{{ displayComparedPrice(rate.before, rate.after) }}</td><td>{{ displayComparedPrice(rate.after, rate.before) }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <p v-if="change.reason" class="change-blocker muted">{{ change.reason }}</p>
          </details>
        </li>
      </ul>
      <a-empty v-else description="没有匹配的模型变更" />
    </a-card>
    <a-card title="AICost 模型目录" class="model-card">
      <a-alert v-if="visibilityState === 'failed'" type="error" show-icon message="当前无法读取 AICost 模型列表，请刷新后重试。未用历史目录补充型号。" />
      <a-alert v-if="state.upstreamCatalog && cnyPerUSD !== 1" class="currency-warning" type="warning" show-icon message="当前服务未启用人民币 1:1 计费，暂不能保存新报价。" />
      <a-tabs v-model:active-key="typeFilter" aria-label="模型类别">
        <a-tab-pane v-for="type in categoryOptions" :key="type" :tab="`${typeLabels[type]} (${categoryCounts[type]})`" />
      </a-tabs>
      <div class="model-filters">
        <a-input v-model:value="search" allow-clear placeholder="搜索模型" aria-label="搜索模型" />
        <a-radio-group v-model:value="listingFilter" aria-label="上架状态" :disabled="state.upstreamOfferings == null">
          <a-radio-button value="all">全部状态</a-radio-button>
          <a-radio-button value="published">已上架</a-radio-button>
          <a-radio-button value="unpublished">未上架</a-radio-button>
        </a-radio-group>
        <a-radio-group v-if="typeFilter === 'image'" v-model:value="imageModeFilter" aria-label="图片模式">
          <a-radio-button value="all">全部</a-radio-button>
          <a-radio-button value="text_to_image">文生图</a-radio-button>
          <a-radio-button value="image_to_image">图生图</a-radio-button>
        </a-radio-group>
      </div>
      <a-table :data-source="filteredRows" :pagination="{ current: tablePage, pageSize: 10, showSizeChanger: false, onChange: (page: number) => { tablePage = page } }" :loading="state.busy" row-key="model_id" class="model-table" table-layout="fixed" :scroll="{ x: 1100 }">
        <template #emptyText>{{ visibilityState === 'ready' ? '没有匹配的模型' : visibilityState === 'failed' ? '模型列表读取失败' : '正在等待 AICost 模型列表' }}</template>
        <a-table-column key="model" title="模型" fixed="left" width="var(--catalog-model-width)">
          <template #default="{ record }">
            <div class="model-name model-identity">
              <ModelIcon :model-id="record.model_id" :upstream="record.catalog?.upstream_spec.icon" />
              <span class="model-id">{{ record.model_id }}</span>
            </div>
            <div class="model-overview">
              <span class="muted">{{ rowModeSummary(record) }}</span>
              <a-tag :color="rowState(record) === '已上架' ? 'green' : undefined">{{ rowState(record) }}</a-tag>
            </div>
            <a-button type="link" size="small" class="detail-link" @click="detailId = record.model_id">查看能力</a-button>
          </template>
        </a-table-column>
        <a-table-column key="description" title="上游说明">
          <template #default="{ record }">
            <span v-if="!description(record)" class="muted">上游未提供说明</span>
            <details v-else class="model-description">
              <summary>
                <span class="description-preview">{{ description(record) }}</span>
                <span class="description-expand">展开说明</span>
                <span class="description-collapse">收起说明</span>
              </summary>
              <div class="description-body">{{ description(record) }}</div>
            </details>
          </template>
        </a-table-column>
        <a-table-column key="connectivity" :title="connectivityTitle" :width="150">
          <template #default="{ record }">
            <div v-if="connectivity(record) !== undefined" class="model-connectivity">
              <a-progress :percent="connectivity(record)" :stroke-color="connectivityColor(connectivity(record)!)" size="small" status="normal" :show-info="false" />
              <span>{{ Number(connectivity(record)!.toFixed(1)) }}%</span>
            </div>
            <span v-else class="muted">暂无统计</span>
          </template>
        </a-table-column>
        <a-table-column key="cost" title="分组价格" :width="310">
          <template #default="{ record }">
            <TieredPricePreview v-if="record.catalog && isTiered(record.catalog)" :model="record.catalog" compact />
            <template v-else-if="catalogPricing[record.model_id]?.channels.length">
              <div v-if="catalogPricing[record.model_id].lowestGroup" class="minimum-price">
                <span class="muted">上游最低估算 · {{ catalogPricing[record.model_id].lowestGroup }}</span>
                <strong v-for="rate in catalogPricing[record.model_id].summary" :key="rate.field" :title="priceDimensions[rate.field]">
                  {{ catalogPricing[record.model_id].unit === 'token' ? `${shortDimensions[rate.field]} ${rate.upstream}/千 Token` : rate.upstream + shortDimensions[rate.field] }}
                </strong>
              </div>
              <details>
                <summary>{{ catalogPricing[record.model_id].channels.length }} 个有报价的渠道</summary>
                <table class="channel-rates">
                  <thead><tr><th>渠道</th><th>单位</th><th>上游估算</th></tr></thead>
                  <tbody v-for="channel in catalogPricing[record.model_id].channels" :key="channel.group">
                    <tr v-for="(rate, index) in channel.rates" :key="rate.field">
                      <th v-if="index === 0" :rowspan="channel.rates.length" scope="rowgroup">{{ channelLabel(channel.group) }}</th>
                      <td>{{ priceDimensions[rate.field] }}</td><td>{{ rate.upstream }}</td>
                    </tr>
                  </tbody>
                </table>
              </details>
            </template>
            <span v-else class="muted">上游未提供可展示的渠道价</span>
            <span v-if="catalogPricing[record.model_id]?.unit === 'token' && catalogPricing[record.model_id]?.channels.length &&
                !catalogPricing[record.model_id].channels.some(channel => channel.rates.length === priceFields.token.length)" class="muted">部分报价 · 缺缓存计费维度</span>
          </template>
        </a-table-column>
        <a-table-column key="offerings" title="操作" fixed="right" width="var(--catalog-actions-width)">
          <template #default="{ record }">
            <div v-if="!hasDefaultOffering(record)" class="offering-item">
              <a-space wrap :size="4">
                <a-button size="small" :disabled="state.busy || !!editBlocker(record)" :title="editBlocker(record) || undefined" @click="openEditor(record)">配置平台售价</a-button>
              </a-space>
            </div>
            <div v-if="hasCatalogImageTest(record)" class="offering-item">
              <a-button size="small" :disabled="state.busy" @click="openImageTest(record)">连通性测试</a-button>
            </div>
            <a-button size="small" style="margin-bottom:8px" :disabled="state.busy || state.mockMode" @click="capabilityEditor = record.model_id">能力配置</a-button>
            <div v-for="item in (record.offerings as UpstreamOffering[]).filter(item => item.public_model_id === record.model_id)" :key="item.offering_id" class="offering-item" role="group" :aria-label="`${item.public_model_id} 操作`">
              <a-space wrap :size="4">
                <a-button size="small" :disabled="state.busy" @click="openEditor(record, item)">
                  {{ editBlocker(record, item) ? '查看售价' : item.pricing_rule ? '修改售价' : '配置平台售价' }}
                </a-button>
                <template v-if="!hasCatalogImageTest(record)">
                  <a-button v-if="!modelTestBlocker(item)" size="small" :disabled="state.busy" @click="openTest(item)">测试模型</a-button>
                  <a-button v-else size="small" :disabled="state.busy" :title="modelTestBlocker(item)" @click="openTest(item)">测试记录</a-button>
                </template>
                <a-popconfirm v-if="item.status === 'published'" title="确认下架该模型？"
                  ok-text="确认" cancel-text="取消" @confirm="state.setUpstreamOfferingEnabled(item.offering_id, false)">
                  <a-button size="small" :disabled="state.busy">下架</a-button>
                </a-popconfirm>
                <a-popconfirm v-if="item.status !== 'published' && item.status !== 'retired'" title="确认上架？上架后用户即可按当前售价调用。" ok-text="确认上架" cancel-text="取消"
                  :disabled="state.busy || !!enableBlocker(record, item)" @confirm="enableOffering(item)">
                  <a-button size="small" :disabled="state.busy || !!enableBlocker(record, item)" :title="enableBlocker(record, item) || undefined">上架</a-button>
                </a-popconfirm>
              </a-space>
            </div>
          </template>
        </a-table-column>
      </a-table>
    </a-card>

    <a-drawer :open="!!selectedRow" title="模型能力详情" width="min(620px, 100vw)" @close="detailId = ''">
      <template v-if="selectedRow">
        <h3 class="model-identity">
          <ModelIcon :model-id="selectedRow.model_id" :upstream="selectedRow.catalog?.upstream_spec.icon" />
          <span class="model-id">{{ selectedRow.model_id }}</span>
        </h3>
        <p class="muted">{{ rowModeSummary(selectedRow) }} · {{ rowState(selectedRow) }}<template v-if="selectedRow.catalog?.billing_unit"> · {{ units[selectedRow.catalog.billing_unit] }}</template></p>
        <p v-if="officialOffering(selectedRow)?.available" class="muted">可配置：{{ configuredModeSummary(selectedRow) }}（不代表已经对用户开放）</p>
        <p v-if="supportReason(selectedRow)" class="model-support-reason">{{ supportReason(selectedRow) }}</p>
        <p v-else-if="modelModeTags(selectedRow).some(tag => !tag.configured)" class="model-support-reason">
          未接通：{{ modelModeTags(selectedRow).filter(tag => !tag.configured).map(tag => tag.label).join('、') }}
        </p>
        <h4>调用协议</h4>
        <p class="muted">上游声明：{{ (selectedRow.catalog?.advertised_protocols ?? []).map(protocol => protocolLabels[protocol] ?? protocol).join('、') || '未提供' }}</p>
        <section v-for="section in [
          { title: '平台可配置', routes: selectedRow.catalog?.configured_api },
          { title: '当前公开接口', routes: selectedRow.offerings.find(item => item.public_model_id === selectedRow?.model_id && item.available)?.api },
        ]" :key="section.title" class="protocol-group">
          <h5>{{ section.title }}</h5>
          <ul v-if="section.routes?.length" class="protocol-list">
            <li v-for="route in section.routes" :key="route.endpoint">
              <strong>{{ protocolLabels[route.protocol] ?? route.protocol }}</strong><span class="muted">{{ protocolSummary(route) }}</span>
              <code>{{ route.endpoint }}</code>
              <span v-if="route.media_inputs" class="muted">素材：{{ Object.entries(route.media_inputs).map(([field, count]) => `${field} × ${count}`).join('、') }}</span>
            </li>
          </ul>
          <p v-else class="muted">暂无</p>
        </section>
      </template>
    </a-drawer>

    <CapabilityTemplateModal v-if="capabilityEditor" :key="capabilityEditor" :api="state.api" :model-id="capabilityEditor" @close="capabilityEditor = null" />
    <a-modal :open="!!priceEditor" title="配置平台售价" width="min(760px, calc(100vw - 32px))" ok-text="保存草稿" cancel-text="取消"
      :confirm-loading="state.busy" :closable="!state.busy" :mask-closable="!state.busy" :keyboard="!state.busy"
      :ok-button-props="{ disabled: state.busy || !editorMarkupValid || cnyPerUSD !== 1 }" :cancel-button-props="{ disabled: state.busy }" @ok="savePrice" @cancel="priceEditor = null">
      <template v-if="priceEditor">
        <a-alert v-if="priceEditor.previousUnit" type="info" show-icon
          :message="`原计费方式为「${units[priceEditor.previousUnit]}」，保存草稿时将采用当前计费方式。`" />
        <a-form class="price-form" layout="vertical" :disabled="state.busy" @finish="savePrice">
          <a-descriptions size="small" :column="1">
            <a-descriptions-item label="AICost 模型 ID">
              <span class="model-identity">
                <ModelIcon :model-id="priceEditor.row.model_id" :upstream="priceEditor.row.catalog?.upstream_spec.icon" />
                <span class="model-id">{{ priceEditor.row.model_id }}</span>
              </span>
            </a-descriptions-item>
            <a-descriptions-item v-if="priceEditor.publicId !== priceEditor.row.model_id" label="对外模型 ID">
              <span class="model-identity">
                <ModelIcon :model-id="priceEditor.row.model_id" :upstream="priceEditor.row.catalog?.upstream_spec.icon" />
                <span class="model-id">{{ priceEditor.publicId }}</span>
              </span>
            </a-descriptions-item>
            <a-descriptions-item label="模型能力">{{ capabilities[priceEditor.capability as keyof typeof capabilities] ?? priceEditor.capability }}</a-descriptions-item>
            <a-descriptions-item label="计费方式">{{ units[priceEditor.unit] }}</a-descriptions-item>
          </a-descriptions>
          <a-form-item label="加价百分比" required class="price-markup"
             extra="AiCost 金额按人民币计，1 元 = 1 积分，不做汇率换算。加价适用于所有渠道，填写 0 表示按上游成本结算。"
            :validate-status="editorMarkup && !editorMarkupValid ? 'error' : undefined"
            :help="editorMarkup && !editorMarkupValid ? '请输入非负十进制数。' : undefined">
            <a-input v-model:value="priceEditor.markupPercent" inputmode="decimal" maxlength="60" suffix="%" aria-label="加价百分比" />
          </a-form-item>
          <a-form-item v-if="['image_edit', 'video_generation'].includes(priceEditor.capability)" label="上游素材传输方式"
            extra="只配置已核实的模型接口。临时 URL 需要部署公网 HTTPS 素材服务；保存后重新上架生效，在途任务使用原合同。Gemini 图片接口不支持此 URL 模式。">
            <a-select v-model:value="priceEditor.mediaInputTransport" aria-label="上游素材传输方式" :options="[
              { value: '', label: '保留当前配置（首次使用现有适配方式）' },
              { value: 'multipart', label: '文件直传（multipart）' },
              { value: 'url', label: '服务器临时 HTTPS URL' },
            ]" />
          </a-form-item>
          <TieredPricePreview v-if="priceEditor.unit === 'tiered' && priceEditor.row.catalog && !priceEditor.row.catalog.ledger_only_available" :model="priceEditor.row.catalog" :markup="editorMarkup" />
          <p v-else-if="priceEditor.row.catalog?.ledger_only_available">没有固定参考价。按核对后的上游实际账单加价结算，账单未到前不会显示为免费。</p>
          <div v-else class="price-comparison">
            <p v-if="priceEditor.unit === 'token'" class="muted">按 Token 计费不预占额度。以下单价仅供参考。</p>
            <p v-else-if="priceEditor.unit === 'request' || priceEditor.unit === 'second'" class="muted">调用前按报价预占额度，最终按实际上游账单加价结算。</p>
            <table>
              <thead><tr><th>渠道</th><th>计费单位</th><th>上游估算成本（元）</th><th>平台估算售价（元）</th></tr></thead>
              <tbody>
                <tr v-for="rate in editorPrices" :key="`${rate.channel}:${rate.field}`">
                  <td>{{ channelLabel(rate.channel) }}</td><td>{{ priceDimensions[rate.field] }}</td><td>{{ rate.upstream }}</td><td>{{ rate.marked }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </a-form>
      </template>
    </a-modal>
    <a-modal :open="!!savedPrice" title="查看平台售价" :footer="null" @cancel="savedPrice = null">
      <template v-if="savedPrice">
        <p class="model-identity">
          <ModelIcon :model-id="savedPrice.offering.model_id" :upstream="savedCatalogModel?.upstream_spec.icon" />
          <span class="model-id">{{ savedPrice.offering.public_model_id }}</span>
        </p>
        <a-alert v-if="savedPrice.reason" type="info" show-icon :message="savedPrice.reason" />
        <a-alert v-if="savedPrice.offering.aicost_billing && Number(savedPrice.offering.aicost_billing.points_per_usd) !== 1" type="warning" show-icon message="该报价仍使用旧换算率。请重新保存售价并上架，新任务才会按人民币 1:1 计费。" />
        <div v-if="(savedPrice.offering.group && savedPrice.offering.pricing_rule?.unit !== 'tiered') || executionGroup(savedPrice.offering)" class="offering-channels muted">
          <span v-if="savedPrice.offering.group && savedPrice.offering.pricing_rule?.unit !== 'tiered'">计价 {{ channelLabel(savedPrice.offering.group) }}</span>
          <span v-if="executionGroup(savedPrice.offering)">{{ savedPrice.offering.execution_group ? '实际执行' : '固定执行' }} {{ channelLabel(executionGroup(savedPrice.offering)!) }}</span>
        </div>
        <a-descriptions v-if="savedPrice.offering.pricing_rule" size="small" :column="1">
           <a-descriptions-item label="已保存报价版本">{{ savedPrice.offering.version }}</a-descriptions-item>
           <a-descriptions-item v-if="savedPrice.offering.aicost_billing?.points_per_usd != null" label="版本锁定换算">每元 {{ savedPrice.offering.aicost_billing.points_per_usd }} 积分</a-descriptions-item>
          <a-descriptions-item v-if="savedPrice.offering.aicost_billing?.markup_percent != null" label="加价百分比">{{ savedPrice.offering.aicost_billing.markup_percent }}%</a-descriptions-item>
          <a-descriptions-item label="计费方式">{{ units[savedPrice.offering.pricing_rule.unit] ?? savedPrice.offering.pricing_rule.unit }}</a-descriptions-item>
          <a-descriptions-item v-if="savedPrice.offering.pricing_rule.unit === 'tiered'" label="结算方式">按实际上游账单加价结算，不预占额度。</a-descriptions-item>
           <a-descriptions-item v-for="field in priceFields[savedPrice.offering.pricing_rule.unit] ?? []" :key="field" :label="`每${priceDimensions[field]}（积分）`">
             {{ state.formatPoints(savedPrice.offering.pricing_rule[field]) }}
          </a-descriptions-item>
        </a-descriptions>
        <p v-else class="muted">暂无已保存的报价。</p>
         <p v-if="savedPrice.offering.ledger_only">按核对后的上游实际账单加价，无固定参考价。</p>
         <TieredPricePreview v-else-if="savedPrice.offering.pricing_rule?.unit === 'tiered' && savedCatalogModel" :model="savedCatalogModel" :markup="savedPrice.offering.aicost_billing?.markup_percent" />
      </template>
    </a-modal>
    <OperatorModelTestModal v-if="testEditor" :state="state" :model-id="testEditor.modelId"
      :icon="testEditor.icon" :blocker="testEditor.blocker" :preferred-mode="testEditor.preferredMode" @close="testEditor = null" />
  </div>
</template>

<style scoped>
.model-config { display: grid; gap: 20px; min-width: 0; }
.model-card :deep(.ant-card-body) { padding: 24px; }
.model-card { min-width: 0; container: catalog-card / inline-size; }
.model-filters { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; margin-bottom: 20px; }
.model-filters :deep(.ant-input-affix-wrapper) { width: min(240px, 100%); }
.catalog-changes { margin: 0; padding: 0; list-style: none; max-height: 360px; overflow: auto; }
.catalog-change { display: grid; align-items: start; grid-template-columns: minmax(0, 1fr) auto; column-gap: 10px; padding: 8px 0; }
.catalog-change + .catalog-change { border-top: 1px solid var(--pro-line); }
.change-details { grid-column: 1; grid-row: 1; margin-top: 2px; }
.change-actions { display: flex; gap: 4px; grid-column: 2; grid-row: 1; }
.change-search { margin-bottom: 8px; max-width: 320px; }
.change-price-preview { margin-left: 8px; font-size: 12px; }
.change-blocker { margin: 6px 0 0; }
.model-identity { display: flex; align-items: center; gap: 8px; min-width: 0; }
.change-model { display: inline-flex; max-width: 100%; vertical-align: middle; margin-inline-end: 8px; }
.model-identity img { flex: none; object-fit: contain; }
.model-id { min-width: 0; overflow-wrap: anywhere; white-space: normal; }
.model-overview { display: flex; flex-wrap: wrap; align-items: baseline; gap: 3px 8px; margin-top: 5px; font-size: 12px; }
.model-overview :deep(.ant-tag) { margin: 0; }
.detail-link { padding-inline: 0; }
.model-support-reason { font-size: 13px; overflow-wrap: anywhere; }
.protocol-list code { overflow-wrap: anywhere; }
.protocol-group { margin-top: 16px; }
.protocol-list { list-style: none; padding: 0; display: grid; gap: 8px; }
.protocol-list li { display: grid; gap: 3px; padding: 8px 12px; border-radius: 6px; background: var(--pro-subtle); }
.model-support-reason { color: var(--pro-warning-text); }
.currency-warning { margin-bottom: 16px; }
.price-markup :deep(.ant-input-affix-wrapper) { width: min(180px, 100%); }
.model-table { --catalog-model-width: 230px; --catalog-actions-width: 220px; }
.model-table :deep(.ant-table) { font-size: 13px; line-height: 1.45; }
.model-table :deep(.ant-table-thead > tr > th) { padding: 10px 12px; }
.model-table :deep(.ant-table-tbody > tr > td) { padding: 8px 12px; vertical-align: top; }
.model-name, .model-description, details, .offering-item { overflow-wrap: anywhere; }
.model-name { font-weight: 500; }
.model-description { margin-top: 0; }
.model-description summary { list-style: none; }
.model-description summary::-webkit-details-marker { display: none; }
.description-preview { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; color: var(--pro-text); }
.description-body { white-space: pre-wrap; margin-top: 4px; }
.description-collapse, .model-description[open] .description-preview, .model-description[open] .description-expand { display: none; }
.model-description[open] .description-collapse { display: inline; }
.model-connectivity { display: grid; grid-template-columns: 72px 42px; align-items: center; gap: 6px; }
.model-connectivity :deep(.ant-progress) { min-width: 0; width: 72px; margin: 0; }
.model-connectivity > span { text-align: right; white-space: nowrap; font-variant-numeric: tabular-nums; }
details { margin-top: 4px; }
summary { cursor: pointer; color: var(--pro-primary); }
.offering-item { display: grid; gap: 4px; justify-items: start; }
.offering-item + .offering-item { border-top: 1px solid var(--pro-line); margin-top: 6px; padding-top: 6px; }
.offering-channels, .minimum-price { display: flex; flex-wrap: wrap; align-items: baseline; gap: 2px 8px; }
.channel-rates { width: 100%; table-layout: fixed; text-align: left; border-collapse: collapse; margin-top: 4px; }
.channel-rates tbody { border-top: 1px solid var(--pro-line); }
.channel-rates th { font-weight: 500; }
.channel-rates th, .channel-rates td { padding: 3px 6px 3px 0; vertical-align: top; }
.price-form .price-comparison { margin-bottom: 18px; }
.price-comparison { overflow-x: auto; }
.price-comparison table { width: 100%; border-collapse: collapse; table-layout: fixed; }
.price-comparison th, .price-comparison td { padding: 6px 8px; text-align: left; vertical-align: top; border-bottom: 1px solid var(--pro-line); overflow-wrap: anywhere; }
.price-form { margin-top: 16px; }
.price-form :deep(.ant-form-item) { margin-bottom: 18px; }
.price-form :deep(.ant-form-item:last-child) { margin-bottom: 8px; }

@container catalog-card (max-width: 720px) {
  .model-table { --catalog-model-width: clamp(88px, 29cqw, 190px); --catalog-actions-width: clamp(104px, 34cqw, 200px); }
  .model-table :deep(.ant-table-cell-fix-left), .model-table :deep(.ant-table-cell-fix-right) { padding-inline: 8px; }
  .model-table :deep(.ant-table-cell-fix-right .ant-btn) { max-width: 100%; height: auto; min-height: 24px; font-size: 12px; white-space: normal; }
  .offering-item { grid-template-columns: minmax(0, 1fr); }
}
@media (max-width: 640px) {
  .model-card :deep(.ant-card-body) { padding: 16px; }
}
</style>
