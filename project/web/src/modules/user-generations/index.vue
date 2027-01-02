<script setup lang="ts">
import TableAction from '../../components/TableAction.vue'
import { computed, onMounted, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { DownloadOutlined, EyeOutlined, ReloadOutlined } from '@ant-design/icons-vue'
import { formatActualCharge } from '../../api/client'
import type { Generation, GenerationDetails } from '../../api/types'
import ModelIcon from '../../components/ModelIcon.vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { taskDeliveryProgressLabel, taskDeliveryLabel, taskSettlementLabel, taskSettlementReason, upstreamQueueNote, showPendingCharge } from '../generations/status'
import GenerationParameters from '../generations/GenerationParameters.vue'
import GenerationProgress from '../generations/GenerationProgress.vue'
import { remainingDownloadSeconds } from './result-expiry'
import { mediaSummary } from './media-summary'

const props = defineProps<{ state: WorkspaceState }>()
const filters = [
  { key: 'all', label: '全部' },
  { key: 'running', label: '生成中' },
  { key: 'downloadable', label: '可下载' },
  { key: 'unfinished', label: '未完成' },
] as const
type FilterKey = typeof filters[number]['key']
const activeFilter = computed<FilterKey>(() => props.state.generationDownloadable ? 'downloadable'
  : props.state.generationUnfinished ? 'unfinished' : props.state.generationStatus === 'in_progress' ? 'running'
  : 'all')

function selectFilter(key: FilterKey) {
  if (key === activeFilter.value) return
  const { state } = props
  if (key === 'downloadable') return state.selectGenerationDownloadable(true)
  if (key === 'unfinished') return state.selectGenerationUnfinished(true)
  return state.selectGenerationStatus(key === 'running' ? 'in_progress' : '')
}

const processingStatuses = new Set(['reserved', 'submitting', 'pending', 'queued', 'running', 'processing', 'in_progress', 'settlement_pending'])
const now = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined
onMounted(() => { clock = setInterval(() => { now.value = Date.now() }, 1000) })
onScopeDispose(() => { if (clock !== undefined) clearInterval(clock) })
function downloadExpired(task: Generation) {
  return task.result_state === 'expired' || (task.type !== 'text' && task.download_available && remainingDownloadSeconds(task.result_expires_at, now.value) === 0)
}
const downloadRemaining = computed(() => remainingDownloadSeconds(props.state.selectedGeneration?.result_expires_at, now.value))

function canSave(task: Generation) {
  return task.type !== 'text' && task.download_available && (!task.result_state || task.result_state === 'available') && !downloadExpired(task)
}
function canRefresh(task: Generation) { return processingStatuses.has(task.status) || task.status === 'submit_unknown' }
function typeLabel(type: Generation['type']) { return ({ text: '文字', image: '图片', video: '视频' })[type] }
function resultLabel(task: Generation) {
  if (canSave(task)) return '可下载'
  if (downloadExpired(task)) return '结果已过期'
  if (task.delivery_status === 'closed' || task.delivery_status === 'unconfirmed') return taskDeliveryLabel(task.delivery_status)
  if (task.delivery_status === 'failed') return '暂无可下载结果'
  if (task.status === 'submit_unknown') return '结果待确认'
  if (task.status === 'failed' || task.status === 'expired') return '暂无可下载结果'
  if (task.result_state === 'pending' || task.delivery_status === 'pending' || (!task.result_state && processingStatuses.has(task.status))) return '等待结果'
  return '暂无可下载结果'
}

function chargedWithoutDelivery(task: Generation) {
  const actual = task.actual_charged_points ?? ''
  return !!task.delivery_status && task.delivery_status !== 'delivered' && !canSave(task) && task.result_state !== 'expired' &&
    /^\d+(?:\.\d+)?$/.test(actual) && /[1-9]/.test(actual)
}

const preview = shallowRef<{ url: string } | null>(null)
const previewMetadata = shallowRef<GenerationDetails>()
const previewState = shallowRef<'idle' | 'loading' | 'ready' | 'error'>('idle')
const generationDetails = computed(() => ({ ...previewMetadata.value, ...props.state.selectedGeneration?.details }))
let previewRequest: AbortController | null = null
function clearPreview() {
  previewRequest?.abort()
  previewRequest = null
  preview.value = null
  previewMetadata.value = undefined
  previewState.value = 'idle'
}
async function loadPreview() {
  const { state } = props
  const task = state.selectedGeneration
  if (!task || !canSave(task) || previewRequest || preview.value) return
  const request = new AbortController()
  previewRequest = request
  previewState.value = 'loading'
  try {
    const url = task.result?.outputs[0]?.url ?? (await state.api.generationURL(task.id, request.signal)).url
    if (previewRequest !== request) return
    preview.value = { url }
    previewState.value = 'ready'
  } catch {
    if (previewRequest === request) previewState.value = 'error'
  } finally {
    if (previewRequest === request) previewRequest = null
  }
}
function previewFailed(event: Event) {
  const url = (event.currentTarget as HTMLImageElement | HTMLVideoElement).getAttribute('src')
  if (!preview.value || preview.value.url !== url) return
  clearPreview()
  previewState.value = 'error'
}
function readPreviewMetadata(event: Event) {
  const el = event.currentTarget as HTMLImageElement | HTMLVideoElement
  if (!preview.value || el.getAttribute('src') !== preview.value.url) return
  if (el instanceof HTMLImageElement && el.naturalWidth > 0 && el.naturalHeight > 0) {
    previewMetadata.value = { image_size: { width: el.naturalWidth, height: el.naturalHeight } }
  } else if (el instanceof HTMLVideoElement) {
    previewMetadata.value = {
      ...(Number.isFinite(el.duration) && el.duration > 0 ? { actual_seconds: el.duration } : {}),
      ...(el.videoWidth > 0 && el.videoHeight > 0 ? { video_resolution: { width: el.videoWidth, height: el.videoHeight } } : {}),
    }
  }
}
// Comparing individual fields means a status poll cannot discard a ready preview for the same result.
watch([
  () => props.state.selectedGeneration?.id,
  () => props.state.selectedGeneration?.type,
  () => !!props.state.selectedGeneration && canSave(props.state.selectedGeneration),
], ([id, type, available]) => {
  clearPreview()
  if (id && available && type === 'image') void loadPreview()
}, { immediate: true, flush: 'sync' })
onScopeDispose(clearPreview)
</script>

<template>
  <div class="generations-page">
    <a-card class="task-card" title="任务记录">
       <div class="task-toolbar" data-workspace-reveal="filters">
        <div class="task-toolbar-filters">
          <div class="task-field">
            <label class="muted" for="generation-type-filter">任务类型</label>
            <a-select :dropdown-match-select-width="false" id="generation-type-filter" class="generation-type-select" :value="state.generationType" :disabled="state.busy" @change="state.selectGenerationType">
              <a-select-option value="">全部</a-select-option>
              <a-select-option value="image">图片</a-select-option>
              <a-select-option value="video">视频</a-select-option>
            </a-select>
          </div>
          <div class="task-field">
            <label class="muted" for="generation-status-filter">任务状态</label>
            <a-select :dropdown-match-select-width="false" id="generation-status-filter" class="generation-type-select" :value="activeFilter" :disabled="state.busy" @change="selectFilter">
              <a-select-option v-for="filter in filters" :key="filter.key" :value="filter.key">{{ filter.label }}</a-select-option>
            </a-select>
          </div>
        </div>
        <span class="muted">页面可见时每 5 秒更新<template v-if="state.generationLastChecked"> · 最近检查：{{ state.formatTime(state.generationLastChecked) }}</template></span>
      </div>
       <a-table class="user-task-table" table-layout="fixed" :data-source="state.generations" :loading="state.busy" :pagination="false" row-key="id" :scroll="{ x: 840 }">
        <template #emptyText>暂无匹配任务</template>
        <a-table-column key="created" title="创建时间" :width="166"><template #default="{ record }"><span class="task-cell-ellipsis" :title="state.formatTime(record.created_at)">{{ state.formatTime(record.created_at) }}</span></template></a-table-column>
        <a-table-column key="model" title="模型与类型" :width="180">
          <template #default="{ record }">
            <strong class="model-label row-model"><ModelIcon :model-id="record.model_id || record.model" :upstream="record.icon" /><span class="task-cell-ellipsis" :title="state.publicText(record.model, 120)">{{ state.publicText(record.model, 120) }}</span></strong>
            <div class="row-secondary"><a-tag>{{ typeLabel(record.type) }}</a-tag></div>
          </template>
        </a-table-column>
        <a-table-column key="parameters" title="生成参数" :width="190">
          <template #default="{ record }">
            <span class="task-cell-ellipsis" :title="mediaSummary(record)">{{ mediaSummary(record) }}</span>
          </template>
        </a-table-column>
        <a-table-column key="status" title="进度 / 最后更新" :width="166">
          <template #default="{ record }">
            <GenerationProgress :task="record" />
            <a-tag v-if="taskSettlementLabel(record) !== '—'" class="row-secondary">{{ taskSettlementLabel(record) }}</a-tag>
            <div class="muted row-secondary task-cell-ellipsis" :title="state.formatTime(record.updated_at)">{{ state.formatTime(record.updated_at) }}</div>
          </template>
        </a-table-column>
         <a-table-column key="actions" title="结果操作" fixed="right" :width="136">
          <template #default="{ record }">
            <div class="row-actions">
                <TableAction :label="canSave(record) ? '查看预览' : '查看详情'" :text="canSave(record) ? '预览' : '详情'" tone="view" :disabled="state.busy" @click="state.viewGeneration(record.id)" />
               <TableAction v-if="canSave(record)" label="下载结果" text="下载" :disabled="state.busy" @click="state.downloadGeneration(record)" />
                <TableAction v-else-if="canRefresh(record)" label="刷新任务状态" text="刷新" :disabled="state.busy" @click="state.refreshGenerationProgress(record)" />
            </div>
             <div class="muted row-secondary result-note">{{ resultLabel(record) }}</div>
          </template>
        </a-table-column>
      </a-table>
      <a-button v-if="state.generationCursor" class="more" :disabled="state.busy" @click="state.nextGenerations">加载更多</a-button>
    </a-card>

    <a-modal :open="!!state.selectedGeneration" title="任务详情" :width="640" @cancel="state.selectedGeneration = null">
      <template v-if="state.selectedGeneration">
        <section class="result-panel" aria-labelledby="generation-result-title">
          <div class="result-heading">
            <h3 id="generation-result-title">生成结果</h3>
            <a-tag :color="canSave(state.selectedGeneration) ? 'green' : 'default'">{{ resultLabel(state.selectedGeneration) }}</a-tag>
          </div>
           <GenerationProgress class="detail-progress" :task="state.selectedGeneration" />
           <a-alert v-if="chargedWithoutDelivery(state.selectedGeneration)" class="delivery-notice" type="warning" show-icon
             message="此任务已有实扣积分，但尚未交付结果。" />
           <p v-if="state.selectedGeneration.result_expires_at && (canSave(state.selectedGeneration) || downloadExpired(state.selectedGeneration))" class="muted result-expiry">
             {{ downloadExpired(state.selectedGeneration) ? '过期时间' : state.selectedGeneration.type === 'text' ? '可查看至' : '可下载至' }}：{{ state.formatTime(state.selectedGeneration.result_expires_at) }}
             <span v-if="canSave(state.selectedGeneration) && downloadRemaining !== undefined">（剩余 {{ Math.floor(downloadRemaining / 60) }} 分 {{ downloadRemaining % 60 }} 秒）</span>
          </p>
          <div v-if="canSave(state.selectedGeneration)" class="preview-frame">
            <template v-if="preview">
              <video v-if="state.selectedGeneration.type === 'video'" :key="preview.url" :src="preview.url" controls playsinline preload="metadata" aria-label="生成视频预览" @loadedmetadata="readPreviewMetadata" @error="previewFailed" />
              <img v-else :key="preview.url" :src="preview.url" alt="生成图片预览" @load="readPreviewMetadata" @error="previewFailed" />
            </template>
            <div v-else class="preview-placeholder" role="status">
              <template v-if="previewState === 'loading'"><a-spin size="small" /> 正在加载预览</template>
              <template v-else-if="previewState === 'error'">暂时无法加载预览，你可以重试或下载结果。</template>
              <template v-else>视频不会自动加载。点击下方按钮后加载，可能消耗较多流量。</template>
            </div>
          </div>
           <p v-else-if="downloadExpired(state.selectedGeneration)" class="muted result-expiry">结果已超过下载有效期，无法预览或下载。</p>
          <div v-if="(state.selectedGeneration.result?.outputs.length ?? 0) > 1" class="detail-actions">
            <a v-for="(output, index) in state.selectedGeneration.result?.outputs" :key="output.url" :href="output.url" target="_blank" rel="noopener noreferrer">查看结果 {{ index + 1 }}</a>
          </div>
          <div v-if="(canSave(state.selectedGeneration) && (previewState === 'error' || (state.selectedGeneration.type === 'video' && previewState === 'idle'))) || canRefresh(state.selectedGeneration)" class="detail-actions">
            <a-button v-if="canSave(state.selectedGeneration) && (previewState === 'error' || (state.selectedGeneration.type === 'video' && previewState === 'idle'))" @click="loadPreview"><template #icon><EyeOutlined /></template>{{ previewState === 'error' ? '重试预览' : '加载视频预览' }}</a-button>
            <a-button v-if="canRefresh(state.selectedGeneration)" :disabled="state.busy" @click="state.refreshGenerationProgress(state.selectedGeneration)"><template #icon><ReloadOutlined /></template>刷新状态</a-button>
          </div>
        </section>
        <a-descriptions bordered size="small" :column="1">
          <a-descriptions-item label="类型 / 模型">
            {{ typeLabel(state.selectedGeneration.type) }} /
            <span class="model-label"><ModelIcon :model-id="state.selectedGeneration.model_id || state.selectedGeneration.model" :upstream="state.selectedGeneration.icon" />{{ state.publicText(state.selectedGeneration.model, 120) }}</span>
          </a-descriptions-item>
            <a-descriptions-item label="任务状态">{{ taskDeliveryProgressLabel(state.selectedGeneration) }}<div v-if="upstreamQueueNote(state.selectedGeneration)" class="muted">{{ upstreamQueueNote(state.selectedGeneration) }}</div></a-descriptions-item>
             <a-descriptions-item label="账务状态">{{ taskSettlementLabel(state.selectedGeneration) }}<div v-if="state.selectedGeneration.settlement_status === 'awaiting_bill'" class="muted">正在等待本次请求的结算账单。结果交付不必等待结算完成。</div><div v-else-if="taskSettlementReason(state.selectedGeneration.settlement_status)" class="muted">{{ taskSettlementReason(state.selectedGeneration.settlement_status) }}</div></a-descriptions-item>
          <a-descriptions-item label="创建时间">{{ state.formatTime(state.selectedGeneration.created_at) }}</a-descriptions-item>
          <a-descriptions-item label="最后更新">{{ state.formatTime(state.selectedGeneration.updated_at) }}</a-descriptions-item>
          <a-descriptions-item label="任务 ID"><code class="task-id">{{ state.publicText(state.selectedGeneration.id, 120) }}</code></a-descriptions-item>
        </a-descriptions>
        <section class="task-parameters" aria-labelledby="generation-parameters-title">
          <h3 id="generation-parameters-title">生成参数与用量</h3>
          <GenerationParameters :type="state.selectedGeneration.type" :details="generationDetails" />
        </section>
        <details :key="state.selectedGeneration.id" class="billing-details">
          <summary>积分明细</summary>
          <a-descriptions size="small" :column="2">
            <a-descriptions-item label="实扣积分">{{ formatActualCharge(state.selectedGeneration) }}</a-descriptions-item>
            <a-descriptions-item label="已退积分">{{ state.formatPoints(state.selectedGeneration.refunded_points) }}</a-descriptions-item>
            <a-descriptions-item label="预占积分">{{ state.formatPoints(state.selectedGeneration.reserved_points) }}</a-descriptions-item>
             <a-descriptions-item v-if="showPendingCharge(state.selectedGeneration)" label="待扣积分">{{ state.formatPoints(state.selectedGeneration.due_points) }}</a-descriptions-item>
          </a-descriptions>
        </details>
      </template>
      <template #footer>
        <a-button v-if="state.selectedGeneration && canSave(state.selectedGeneration)" type="primary" :disabled="state.busy || previewState === 'loading'" @click="state.downloadGeneration(state.selectedGeneration)"><template #icon><DownloadOutlined /></template>下载结果</a-button>
      </template>
    </a-modal>
  </div>
</template>

<style scoped>
.task-toolbar { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 12px; margin-bottom: 16px; }
.task-toolbar-filters { display: flex; flex-wrap: wrap; min-width: 0; max-width: 100%; gap: 10px 16px; }
.task-field, .result-heading { display: flex; align-items: center; gap: 8px; }
.task-field { min-width: 0; max-width: 100%; }
.task-field label { flex: none; }
.generation-type-select { width: 115px; }
.task-id { overflow-wrap: anywhere; }
.model-label { display: inline-flex; align-items: center; gap: 6px; margin-inline-end: 6px; vertical-align: middle; overflow-wrap: anywhere; }
.user-task-table :deep(.ant-table-thead > tr > th) { white-space: nowrap; }
.row-model { display: flex; min-width: 0; margin-inline-end: 0; }
.task-cell-ellipsis { display: block; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.row-secondary { margin-top: 4px; font-size: 13px; }
.row-actions { display: flex; gap: 12px; }
.row-actions :deep(.ant-btn-link) { height: auto; padding: 0; }
.more { margin-top: 16px; }
.result-panel { margin-bottom: 16px; padding: 14px; border: 1px solid var(--pro-line); border-radius: 12px; background: var(--pro-subtle); }
.result-heading h3 { margin: 0; font-size: 16px; }
.detail-progress { margin-top: 12px; }
.delivery-notice { margin-block: 14px; }
.result-expiry { margin: 8px 0 0; }
.preview-frame { margin-top: 12px; overflow: hidden; border: 1px solid var(--pro-line); border-radius: 8px; background: var(--pro-surface); }
.preview-frame img, .preview-frame video { display: block; width: 100%; max-height: min(45vh, 420px); object-fit: contain; }
.preview-frame video { background: var(--pro-media-bg); }
.preview-placeholder { padding: 20px 12px; text-align: center; }
.detail-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; margin-top: 12px; }
.task-parameters { margin-top: 16px; }
.task-parameters h3 { margin: 0 0 8px; font-size: 14px; }
.billing-details { margin-top: 14px; }
.billing-details summary { color: var(--pro-muted); cursor: pointer; }
.billing-details :deep(.ant-descriptions) { margin-top: 8px; }
@media (max-width: 600px) {
  .task-toolbar-filters, .task-field { width: 100%; }
  .task-field label { min-width: 64px; }
  .task-field .ant-select { flex: 1; }
}
</style>
