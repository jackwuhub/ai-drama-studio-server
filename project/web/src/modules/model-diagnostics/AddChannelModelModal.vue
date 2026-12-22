<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import type { UpstreamCatalogModel, UpstreamChannel, UpstreamModelType, UpstreamOffering } from '../../api/types'
import type { NewOperatorModelSelection } from '../../api/model-templates'
import type { WorkspaceState } from '../../workspace/use-workspace'
import ModelIcon from '../../components/ModelIcon.vue'
import { formatBusinessNumber, formatBusinessPercent } from '../../shared/business-number'
import { filterPickerModels, pickerCatalogCapabilityMatches, pickerModelType, unlistedModels, type PickerCatalogModel } from './model-picker'
import { validMarkup } from './pricing'

const { state } = defineProps<{ state: WorkspaceState }>()
const emit = defineEmits<{ close: []; configure: [selection: UpstreamOffering | NewOperatorModelSelection] }>()
const channels = ref<UpstreamChannel[]>([]), channel = ref(''), snapshotId = ref('')
const choices = ref<PickerCatalogModel[]>([])
const search = ref(''), selected = ref('')
const busy = ref(false), error = ref('')
const types = { text: '文本', image: '图片', video: '视频', other: '待确认' }
const categories = { all: '全部', ...types }
const categoryKeys = Object.keys(categories) as (keyof typeof categories)[]
const category = ref<keyof typeof categories>('all')
const page = ref(1)
const selectedChannel = computed(() => channels.value.find(item => item.id === channel.value))
const scope = computed(() => selectedChannel.value?.credential_scope)
const canCreate = computed(() => channel.value === 'aicost' || scope.value?.startsWith('channel:'))
const exit = () => channel.value === 'aicost' ? undefined : canCreate.value ? channel.value : channel.value.replace(/^aicost-/, '')
const rows = computed(() => unlistedModels(choices.value, state.upstreamOfferings, scope.value, channel.value === 'aicost'))
const searched = computed(() => filterPickerModels(rows.value, 'all', search.value))
const counts = computed(() => {
  const result = { all: searched.value.length, text: 0, image: 0, video: 0, other: 0 }
  for (const row of searched.value) result[pickerModelType(row)]++
  return result
})
const matches = computed(() => filterPickerModels(searched.value, category.value, ''))
watch([category, search, channel], () => { page.value = 1; selected.value = '' }, { flush: 'sync' })
const picked = computed(() => matches.value.find(row => row.model_id === selected.value))
const configuredEndpoints = [
  { value: 'openai_chat', label: '文本 · /v1/chat/completions' }, { value: 'openai_responses', label: '文本 · /v1/responses' },
  { value: 'anthropic_messages', label: '文本 · /v1/messages' }, { value: 'gemini_generate_content', label: '文本 · /v1beta/models/{model}:generateContent' },
  { value: 'openai_images', label: '文生图 · /v1/images/generations' }, { value: 'openai_image_edit', label: '图生图 · /v1/images/edits' },
  { value: 'openai_videos', label: '视频 · /v1/videos' },
]
const protocol = ref(''), billingGroup = ref(''), markup = ref(''), upstreamRate = ref('')
const media = computed(() => ['openai_images', 'openai_image_edit', 'openai_videos'].includes(protocol.value))
const billingUnit = ref<'request' | 'second'>('request')
const useOperatorDeclaration = ref(false)
const hasCatalogPrice = computed(() => !!snapshotId.value && !!picked.value?.catalog?.capability &&
  pickerCatalogCapabilityMatches(picked.value) &&
  !!(picked.value.catalog.billing_unit || picked.value.catalog.ledger_only_available))
const needsDeclaration = computed(() => !!picked.value && !picked.value.offering && (!hasCatalogPrice.value || useOperatorDeclaration.value))
let defaultMarkup = ''
watch(() => picked.value?.model_id, () => {
  useOperatorDeclaration.value = false
  protocol.value = ''
  const groups = picked.value?.catalog?.upstream_spec.enable_groups
  billingGroup.value = Array.isArray(groups) && groups.length === 1 && typeof groups[0] === 'string' && groups[0] !== 'auto' ? groups[0] : ''
  markup.value = defaultMarkup
  upstreamRate.value = ''
  billingUnit.value = 'request'
}, { flush: 'sync' })
const ready = computed(() => !!picked.value && (!!picked.value.offering || canCreate.value && (!needsDeclaration.value ||
  !!protocol.value && !!billingGroup.value.trim() && validMarkup(markup.value.trim()) &&
  (!media.value || !upstreamRate.value.trim() || validMarkup(upstreamRate.value.trim()) && Number(upstreamRate.value) > 0))))
const description = (item?: UpstreamCatalogModel) => typeof item?.upstream_spec.description === 'string' ? item.upstream_spec.description : ''
const statistics = computed(() => new Map(state.upstreamModelStatistics?.models.filter(item => item.success_rate_available).map(item => [item.model_name, item.success_rate])))
function connectivityLabel(modelId: string) {
  const rate = statistics.value.get(modelId)
  return formatBusinessPercent(rate)
}

async function run(fn: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try { await fn() } catch (cause) { error.value = state.explain(cause) } finally { busy.value = false }
}
async function loadModels() {
  selected.value = ''
  choices.value = []
  snapshotId.value = ''
  defaultMarkup = ''
  const { items, imports_disabled } = await state.api.upstreamModels()
  if (imports_disabled) return
  const snap = items.find(item => item.source_scope === scope.value)
  const found = new Map<string, PickerCatalogModel>()
  // Live visibility discovers models missing from the catalog, but does not gate saved catalog entries.
  const visible = await state.api.upstreamModelVisibility(exit()).catch(() => undefined)
  for (const model_id of visible?.model_ids ?? []) found.set(model_id, { model_id, type: 'other', upstream_spec: {} })
  if (snap) {
    const catalog = await state.api.upstreamModelCatalog(snap.id)
    defaultMarkup = catalog.default_markup_percent ?? ''
    snapshotId.value = snap.id
    for (const type of Object.keys(types) as UpstreamModelType[]) {
      for (const item of catalog[type] ?? []) found.set(item.model_id, { ...item, type })
    }
  } else {
    defaultMarkup = (await state.api.upstreamMarkup()).markup_percent
  }
  choices.value = [...found.values()]
}
onMounted(() => run(async () => {
  channels.value = (await state.api.upstreamChannels()).items.filter(item => item.adapter === 'aicost')
  channel.value = channels.value[0]?.id ?? ''
  if (state.upstreamOfferings == null) await state.refreshUpstreamOfferings()
  if (channel.value) await loadModels()
}))
function chooseChannel(value: string) {
  return run(async () => { channel.value = value; category.value = 'all'; search.value = ''; await loadModels() })
}
function refresh() {
  return run(async () => { await state.api.syncUpstreamModels(exit()); await state.refreshUpstreamOfferings(); await loadModels() })
}
function continueConfiguration() {
  const row = picked.value, boundChannel = selectedChannel.value
  if (busy.value || !row || !boundChannel || !ready.value) return
  if (row.offering) { emit('configure', row.offering); return }
  const item = row.catalog
  const rate = media.value ? upstreamRate.value.trim() : ''
  const declared = needsDeclaration.value
  if (!declared && !item?.capability) return
  // Candidate selection is in-memory; the editor owns the single create/save transaction.
  const selection: NewOperatorModelSelection = {
    channel: boundChannel,
    modelId: row.model_id,
    modelType: declared ? protocol.value === 'openai_videos' ? 'video' : media.value ? 'image' : 'text' : pickerModelType(row),
    snapshotId: snapshotId.value || undefined, // Read-only capability reference, independent of the price source.
    catalogModel: declared ? undefined : item,
    upstreamDescription: description(item), icon: item?.upstream_spec.icon,
    price: declared
      ? { operator_declared: { model_id: row.model_id, protocol: protocol.value, billing_group: billingGroup.value.trim(), markup_percent: markup.value.trim(),
          ...(rate ? { upstream_usd: rate, billing_unit: protocol.value === 'openai_videos' ? billingUnit.value : 'request' } : {}) } }
      : { catalog_price: { snapshot_id: snapshotId.value, model_id: row.model_id, capability: item?.capability,
          expected_version: 0, markup_percent: defaultMarkup || undefined, ledger_only: item?.ledger_only_available || undefined } },
  }
  emit('configure', selection)
}
</script>

<template>
  <a-modal open centered title="添加模型" width="min(940px, calc(100vw - 24px))" :mask-closable="!busy" :closable="!busy" :keyboard="!busy"
    ok-text="继续配置" cancel-text="取消" :confirm-loading="busy" :ok-button-props="{ disabled: !ready }" @ok="continueConfiguration" @cancel="emit('close')">
    <div class="picker">
      <a-alert v-if="error" type="error" show-icon :message="error" />
      <a-alert v-if="state.upstreamOfferings == null && !busy" type="warning" show-icon message="未能读取平台上架状态，暂不能选择模型。" />
      <div class="picker-filters">
        <a-select aria-label="渠道" placeholder="选择渠道" :value="selectedChannel?.id" :options="channels.map(item => ({ label: item.name, value: item.id }))" :disabled="busy" @change="chooseChannel" />
        <a-input v-model:value="search" aria-label="搜索未添加的模型" placeholder="搜索模型 ID" allow-clear />
        <a-button :disabled="busy || !channel || state.modelImportsDisabled" @click="refresh">同步目录</a-button>
      </div>
      <a-radio-group v-model:value="category" class="picker-categories" size="small" aria-label="未添加模型分类" :disabled="busy">
        <a-radio-button v-for="key in categoryKeys" :key="key" :value="key">{{ categories[key] }} ({{ formatBusinessNumber(counts[key]) }})</a-radio-button>
      </a-radio-group>
      <p class="picker-hint">这里显示尚未保存正式配置的型号。选择不会创建记录；在配置窗口保存后，型号才会进入「未上架」。</p>
       <div class="picker-table-scroll" tabindex="0" role="region" aria-label="可添加模型列表">
       <a-table :data-source="matches" :loading="busy" row-key="model_id" size="small" table-layout="fixed"
         :pagination="{ current: page, pageSize: 5, showSizeChanger: false, hideOnSinglePage: true, size: 'small', onChange: (value: number) => { page = value } }">
        <template #emptyText>{{ channel ? '当前分类没有匹配的未添加模型' : '暂无可用渠道' }}</template>
        <a-table-column key="model" title="模型" :width="'34%'">
          <template #default="{ record }">
            <label class="picker-name">
              <a-radio :aria-label="`选择 ${record.model_id}`" :checked="selected === record.model_id" :disabled="busy" @change="selected = record.model_id" />
              <ModelIcon :model-id="record.model_id" :upstream="record.catalog?.upstream_spec.icon" />
              <span>{{ record.model_id }}</span>
            </label>
          </template>
        </a-table-column>
        <a-table-column key="info" title="类型与上游说明">
          <template #default="{ record }">
            <a-tag>{{ types[pickerModelType(record)] }}</a-tag>
            <span v-if="record.offering">尚未保存配置，可继续编辑</span>
            <span v-else-if="!canCreate">待确认 · 此旧渠道不支持新增型号</span>
            <span v-else class="picker-description" :title="description(record.catalog)">{{ description(record.catalog) || '上游未提供说明' }}</span>
          </template>
        </a-table-column>
        <a-table-column key="connectivity" title="连通率" :width="92">
          <template #default="{ record }">{{ connectivityLabel(record.model_id) }}</template>
        </a-table-column>
       </a-table>
       </div>
      <template v-if="picked && !picked.offering && canCreate">
        <a-checkbox v-if="hasCatalogPrice" v-model:checked="useOperatorDeclaration">使用运营填写的请求配置</a-checkbox>
        <a-form v-if="needsDeclaration" layout="vertical" class="picker-declaration">
          <p class="muted">请求地址由所选渠道和下列接口决定。继续配置前不会保存此处填写的内容。</p>
          <a-form-item label="请求接口" required><a-select v-model:value="protocol" :options="configuredEndpoints" aria-label="请求接口" /></a-form-item>
          <a-form-item label="渠道计费分组" required><a-input v-model:value="billingGroup" aria-label="渠道计费分组" /></a-form-item>
          <a-form-item label="加价百分比" required><a-input v-model:value="markup" suffix="%" inputmode="decimal" aria-label="加价百分比" /></a-form-item>
          <a-form-item v-if="media" label="已知上游单价（元，可选）" extra="未知时可留空。仍能配置和实测；可上架展示，但不会开放用户调用。">
            <a-input v-model:value="upstreamRate" inputmode="decimal" aria-label="已知上游单价" />
            <a-select v-if="protocol === 'openai_videos' && upstreamRate.trim()" v-model:value="billingUnit" :options="[{ value: 'request', label: '按次' }, { value: 'second', label: '按秒' }]" aria-label="计费单位" />
          </a-form-item>
        </a-form>
      </template>
    </div>
  </a-modal>
</template>

<style scoped>
.picker { max-height:65dvh; overflow:auto; overscroll-behavior:contain }
.picker-filters { display:grid; grid-template-columns:minmax(105px, 1fr) minmax(100px, 2fr) auto; gap:8px; margin-top:8px }
.picker-categories { display:inline-flex; max-width:100%; flex-wrap:wrap; gap:4px; margin-top:8px }
.picker-categories :deep(.ant-radio-button-wrapper) { border-radius:999px; border-inline-start-width:1px; white-space:nowrap }
.picker-categories :deep(.ant-radio-button-wrapper::before) { display:none }
.picker-hint { margin:8px 0; color:var(--pro-muted, #666) }
.picker-table-scroll { max-height: min(31dvh, 260px); overflow: auto; }
.picker-declaration { margin-top: 12px }
.picker-name { display:flex; align-items:center; gap:6px; overflow-wrap:anywhere; cursor:pointer }
.picker-description { display:-webkit-box; -webkit-box-orient:vertical; -webkit-line-clamp:2; overflow:hidden }
@media (max-width:540px) {
  .picker-filters { grid-template-columns:minmax(0, 1fr) auto }
  .picker-filters :deep(.ant-input-affix-wrapper) { grid-column:1 / -1; grid-row:2 }
}
</style>
