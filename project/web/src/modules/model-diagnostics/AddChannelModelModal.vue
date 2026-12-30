<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { AICOST_CHANNEL_SCOPE } from '../../api/types'
import type { UpstreamChannel, UpstreamOffering } from '../../api/types'
import type { NewOperatorModelSelection } from '../../api/model-templates'
import type { WorkspaceState } from '../../workspace/use-workspace'
import ModelIcon from '../../components/ModelIcon.vue'
import { formatBusinessNumber } from '../../shared/business-number'
import { filterPickerModels, pickerCategoryProtocol, pickerModelType, pickerRequestInterface, unlistedModels, type PickerCatalogModel, type PickerRow } from './model-picker'
import { isXiaoxiaoChannel } from './xiaoxiao-pilot'
import { xiaoxiaoProtocolChoices, xiaoxiaoVideoContract } from './xiaoxiao-catalog'

const { state } = defineProps<{ state: WorkspaceState }>()
const emit = defineEmits<{ close: []; configure: [selection: NewOperatorModelSelection | UpstreamOffering, catalog?: PickerCatalogModel, snapshotId?: string] }>()
const channels = ref<UpstreamChannel[]>([]), channel = ref('')
const choices = ref<PickerCatalogModel[]>([])
const candidates = ref<PickerRow[]>([])
const search = ref(''), selected = ref('')
const busy = ref(false), error = ref('')
const types = { text: '文本', image: '图片', video: '视频', other: '待确认' }
const exactXiaoxiaoVideoAliases = new Set(['seedance-2.5-480p'])
const categories = { all: '全部', ...types }
const categoryKeys = Object.keys(categories) as (keyof typeof categories)[]
const category = ref<keyof typeof categories>('all')
const page = ref(1)
const selectedChannel = computed(() => channels.value.find(item => item.id === channel.value))
const scope = computed(() => selectedChannel.value?.credential_scope)
const xiaoxiao = computed(() => !!selectedChannel.value && isXiaoxiaoChannel(selectedChannel.value))
const isAICostChannel = (item: UpstreamChannel) => item.id === 'aicost' && item.adapter === 'aicost' && item.credential_scope === AICOST_CHANNEL_SCOPE
const isConfiguredAICost = (item: UpstreamChannel) => isAICostChannel(item) && item.configured === true
const aicost = computed(() => !!selectedChannel.value && isConfiguredAICost(selectedChannel.value))
const offeringsLoaded = computed(() => (aicost.value ? state.aicostOfferingsLoaded : state.defaultOfferingsLoaded) ?? state.upstreamOfferings != null)
const publishedModels = computed(() => new Map((state.upstreamOfferings ?? []).filter(item => item.credential_scope === scope.value && item.status === 'published').map(item => [item.model_id, item])))
const aicostOfferings = computed(() => new Map((state.upstreamOfferings ?? []).filter(item => item.credential_scope === AICOST_CHANNEL_SCOPE && item.status !== 'retired').map(item => [item.model_id, item])))
const rows = computed<PickerRow[]>(() => {
  if (aicost.value) return candidates.value.map(row => ({ ...row, offering: aicostOfferings.value.get(row.model_id) }))
  if (!xiaoxiao.value) return []
  const unlisted = unlistedModels(choices.value, state.upstreamOfferings, scope.value, false)
  const byId = new Map(unlisted.map(row => [row.model_id, row]))
  // A published model is an entry point to its existing configuration, never a new draft.
  for (const catalog of choices.value) if (!byId.has(catalog.model_id)) byId.set(catalog.model_id, { model_id: catalog.model_id, catalog, offering: publishedModels.value.get(catalog.model_id) })
  for (const offering of state.upstreamOfferings ?? []) {
    if (offering.credential_scope === scope.value && offering.status !== 'retired' && !byId.has(offering.model_id)) {
      byId.set(offering.model_id, { model_id: offering.model_id, offering })
    }
  }
  const typed = search.value.trim()
  if (typed && !byId.has(typed)) {
    byId.set(typed, { model_id: typed })
  }
  return [...byId.values()]
})
const modelType = (row: PickerRow) => {
  if (aicost.value) return row.candidateType ?? 'other'
  const saved = pickerModelType(row)
  if (saved !== 'other' || !xiaoxiao.value) return saved
  if (exactXiaoxiaoVideoAliases.has(row.model_id)) return 'video'
  if (row.catalog && row.catalog.type !== 'other') return row.catalog.type
  if (xiaoxiaoVideoContract(row.catalog, row.model_id, 'openai_videos')) return 'video'
  return 'other'
}
const searched = computed(() => filterPickerModels(rows.value, 'all', search.value))
const counts = computed(() => {
  const result = { all: searched.value.length, text: 0, image: 0, video: 0, other: 0 }
  for (const row of searched.value) result[modelType(row)]++
  return result
})
const matches = computed(() => filterPickerModels(searched.value, category.value, '', modelType))
watch([category, search, channel], () => { page.value = 1; selected.value = '' }, { flush: 'sync' })
watch(search, value => { if (xiaoxiao.value && value.trim()) category.value = 'all' })
const picked = computed(() => matches.value.find(row => row.model_id === selected.value))
const pickedPublished = computed(() => picked.value?.offering?.status === 'published' ? picked.value.offering : undefined)
const pickedExisting = computed(() => aicost.value ? picked.value?.offering : pickedPublished.value)
const protocolHints = computed(() => xiaoxiao.value && picked.value ? xiaoxiaoProtocolChoices(picked.value.catalog, modelType(picked.value),
  picked.value.offering?.request_protocol ?? picked.value.offering?.api?.[0]?.protocol) : undefined)
const snapshotStatus = ref<'pending' | 'ready'>()
const snapshotAt = ref<string>()
const pickedType = computed(() => picked.value ? modelType(picked.value) : 'other')
const pickedInterface = computed(() => {
  if (pickedType.value === 'other') return undefined
  return pickerRequestInterface(protocolHints.value?.initial ?? pickerCategoryProtocol(pickedType.value))
})
const ready = computed(() => !busy.value && !!picked.value && (
  (aicost.value || xiaoxiao.value) && offeringsLoaded.value && (!!pickedExisting.value || !!pickedInterface.value)))
async function run(fn: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try { await fn() } catch (cause) { error.value = state.explain(cause) } finally { busy.value = false }
}
async function loadModels() {
  if (aicost.value) {
    if (!offeringsLoaded.value) await state.refreshUpstreamOfferings()
    const report = await state.api.aicostCandidates()
    if (report.source_scope !== AICOST_CHANNEL_SCOPE || report.publishable !== false) throw new Error('无法确认 AICost 候选目录的渠道。')
    snapshotStatus.value = report.snapshot_status
    snapshotAt.value = report.observed_at
    candidates.value = report.candidates.map(({ model_id, kind }) => ({
      model_id, candidateType: kind === 'text' || kind === 'image' || kind === 'video' ? kind : 'other',
    }))
    return
  }
  if (xiaoxiao.value) {
    selected.value = ''
    choices.value = []
    if (!offeringsLoaded.value) await state.refreshUpstreamOfferings()
    const ids = await state.api.upstreamModelIDs()
    const found = new Map<string, PickerCatalogModel>()
    for (const id of ids.model_ids ?? []) {
      const type = ids.model_categories?.[id]
      found.set(id, { model_id: id, upstream_spec: {}, type: type === 'text' || type === 'image' || type === 'video' ? type : 'other' })
    }
    choices.value = [...found.values()]
  }
}
onMounted(() => run(async () => {
  const { items } = await state.api.upstreamChannels()
  channels.value = items.filter(item => isXiaoxiaoChannel(item) || isAICostChannel(item))
  channel.value = channels.value.find(isXiaoxiaoChannel)?.id ?? channels.value.find(isConfiguredAICost)?.id ?? ''
  if (channel.value) await loadModels()
}))
function chooseChannel(value: string) {
  const next = channels.value.find(item => item.id === value)
  if (!next || (isAICostChannel(next) && !isConfiguredAICost(next))) return
  return run(async () => {
    channel.value = value; category.value = 'all'; search.value = ''
    candidates.value = []; snapshotStatus.value = undefined; snapshotAt.value = undefined
    await loadModels()
  })
}
function continueConfiguration() {
  const row = picked.value, boundChannel = selectedChannel.value
  const requestInterface = pickedInterface.value
  if (busy.value || !row || !boundChannel || !ready.value) return
  if (pickedExisting.value) {
    emit('configure', pickedExisting.value)
    return
  }
  if (!requestInterface) return
  // AICost hands off only identity and the operator's choice, not upstream configuration.
  const selection: NewOperatorModelSelection = {
    channel: boundChannel,
    modelId: row.model_id,
    modelType: requestInterface.type,
    requestProtocol: requestInterface.value,
    ...(xiaoxiao.value ? { catalogModel: row.catalog } : {}),
    ...(row.offering ? { existingOffering: row.offering } : {}),
  }
  emit('configure', selection)
}
</script>

<template>
  <a-modal open centered title="添加模型" width="min(940px, calc(100vw - 24px))" :mask-closable="!busy" :closable="!busy" :keyboard="!busy"
    :ok-text="pickedExisting ? '打开现有配置' : '继续配置'" cancel-text="取消" :confirm-loading="busy" :ok-button-props="{ disabled: !ready }" @ok="continueConfiguration" @cancel="emit('close')">
    <div class="picker">
      <a-alert v-if="xiaoxiao && selectedChannel?.configured === false" type="info" show-icon message="笑笑渠道尚未配置本地凭据。可以查看已保存模型。" />
      <a-alert v-if="error" type="error" show-icon :message="error" />
      <a-alert v-if="aicost && snapshotStatus === 'pending'" type="info" show-icon message="首次目录同步尚未完成，可以稍后重新读取快照。" />
      <a-alert v-if="(xiaoxiao || aicost) && !offeringsLoaded && !busy" type="warning" show-icon message="未能读取平台上架状态，暂不能选择模型。" />
      <div class="picker-filters">
        <a-select :dropdown-match-select-width="false" aria-label="渠道" placeholder="选择渠道" :value="selectedChannel?.id" :options="channels.map(item => ({ label: isAICostChannel(item) && !isConfiguredAICost(item) ? item.name + '（未配置凭据）' : item.name, value: item.id, disabled: isAICostChannel(item) && !isConfiguredAICost(item) }))" :disabled="busy" @change="chooseChannel" />
        <a-input v-model:value="search" aria-label="搜索可添加的模型" :placeholder="aicost ? '搜索候选模型 ID' : '搜索或输入模型 ID'" :maxlength="200" allow-clear />
        <a-button v-if="aicost && (error || !offeringsLoaded)" :disabled="busy" @click="run(loadModels)">重试</a-button>
        <a-button v-else-if="aicost && snapshotStatus === 'pending'" :disabled="busy" @click="run(loadModels)">重新读取</a-button>
      </div>
      <a-radio-group v-model:value="category" class="picker-categories" aria-label="可添加模型分类" :disabled="busy">
        <a-radio-button v-for="key in categoryKeys" :key="key" :value="key">{{ categories[key] }} ({{ formatBusinessNumber(counts[key]) }})</a-radio-button>
      </a-radio-group>
       <p class="picker-hint" v-if="selectedChannel">{{ aicost ? '模型按目录类别进入配置，保存后才会建档。' : '模型 ID 由后台自动更新，平台配置由运营填写。' }}<template v-if="aicost && snapshotAt"> 最近同步：{{ state.formatTime(snapshotAt) }}。</template></p>
       <div class="picker-table-scroll" tabindex="0" role="region" :aria-label="xiaoxiao ? '笑笑目录模型列表' : '可添加模型列表'">
       <a-table :data-source="matches" :loading="busy" row-key="model_id" table-layout="fixed" :scroll="aicost ? undefined : { x: 490 }"
         :pagination="{ current: page, pageSize: 5, showSizeChanger: false, hideOnSinglePage: true, onChange: (value: number) => { page = value } }">
          <template #emptyText>{{ !channel ? '暂无可用渠道' : aicost ? (error ? '未能读取候选快照' : busy ? '正在读取候选快照' : snapshotStatus === 'pending' ? '等待首次目录同步' : '暂无匹配的候选模型') : '暂无匹配的模型，可手动输入模型 ID' }}</template>
        <a-table-column key="model" title="模型">
          <template #default="{ record }">
            <label class="picker-name">
               <a-radio :aria-label="`选择 ${record.model_id}`" :checked="selected === record.model_id" :disabled="busy || !offeringsLoaded" @change="selected = record.model_id" />
               <ModelIcon :model-id="record.model_id" :fallback="modelType(record) === 'video' ? 'video' : undefined" />
              <span>{{ record.model_id }}</span>
            </label>
          </template>
        </a-table-column>
         <a-table-column key="info" :title="aicost ? '目录分类' : '类型与状态'" :width="aicost ? 105 : 260">
          <template #default="{ record }">
             <a-tag>{{ types[modelType(record)] }}</a-tag>
             <a-tag v-if="publishedModels.has(record.model_id)" color="green">已上架</a-tag>
             <span v-else-if="record.offering" class="picker-description">{{ aicost ? '已有未上架配置' : '已有未上架记录，保存时复用' }}</span>
          </template>
        </a-table-column>
       </a-table>
       </div>
      <p v-if="pickedPublished" class="picker-hint" role="status">此模型已上架，将打开现有配置，不会重复添加。</p>
      <p v-else-if="pickedExisting" class="picker-hint" role="status">此模型已有未上架配置，将打开现有配置，不会重复添加。</p>
       <p v-else-if="picked && pickedType === 'other'" class="picker-hint" role="status">该型号的类别待确认，确认后可继续配置。</p>
    </div>
  </a-modal>
</template>

<style scoped>
.picker { display:grid; gap:14px; max-height:65dvh; overflow:auto; overscroll-behavior:contain; overflow-wrap:anywhere }
.picker-filters { display:grid; grid-template-columns:minmax(105px, 1fr) minmax(100px, 2fr) auto; gap:8px }
.picker-categories { display:inline-flex; max-width:100%; flex-wrap:wrap; gap:4px }
.picker-categories :deep(.ant-radio-button-wrapper) { border-radius:999px; border-inline-start-width:1px; white-space:nowrap }
.picker-categories :deep(.ant-radio-button-wrapper::before) { display:none }
.picker-hint { margin:0; color:var(--pro-muted, #666) }
.picker-table-scroll { max-height: min(31dvh, 260px); overflow: auto; }
.picker-name { display:flex; align-items:center; gap:6px; overflow-wrap:anywhere; cursor:pointer }
.picker-description { display:-webkit-box; -webkit-box-orient:vertical; -webkit-line-clamp:2; overflow:hidden }
@media (max-width:540px) {
  .picker-filters { grid-template-columns:minmax(0, 1fr) auto }
  .picker-filters :deep(.ant-input-affix-wrapper) { grid-column:1 / -1; grid-row:2 }
}
</style>
