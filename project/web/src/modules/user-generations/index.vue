<script setup lang="ts">
import TableAction from '../../components/TableAction.vue'
import { computed, onScopeDispose, shallowRef, watch } from 'vue'
import { DownloadOutlined, EyeOutlined, ReloadOutlined } from '@ant-design/icons-vue'
import { ApiError, formatActualCharge } from '../../api/client'
import type { AsyncTextResult, Generation, GenerationDetails } from '../../api/types'
import ModelIcon from '../../components/ModelIcon.vue'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { asyncSubmissionTimeoutNote, asyncTextDelivered, queueFailureReason, taskDeliveryProgressLabel, taskDeliveryLabel, taskSettlementLabel, taskSettlementReason, upstreamQueueNote } from '../generations/status'
import GenerationParameters from '../generations/GenerationParameters.vue'
import GenerationProgress from '../generations/GenerationProgress.vue'

const props = defineProps<{ state: WorkspaceState }>()
const baseFilters = [
  { key: 'all', label: '全部', countKey: 'all' },
  { key: 'running', label: '生成中', countKey: 'in_progress' },
  { key: 'downloadable', label: '可下载', countKey: 'download_available' },
  { key: 'unfinished', label: '未完成', countKey: 'unfinished' },
] as const
const queuedFilter = { key: 'queued', label: '平台排队', countKey: 'platform_queued' } as const
const supportsQueue = computed(() => props.state.generationSummary?.platform_queued !== undefined)
const filters = computed(() => supportsQueue.value ? [...baseFilters, queuedFilter] : baseFilters)
type FilterKey = typeof filters.value[number]['key']
type CountKey = typeof filters.value[number]['countKey']
const activeFilter = computed<FilterKey>(() => props.state.generationDownloadable ? 'downloadable'
  : props.state.generationUnfinished ? 'unfinished' : props.state.generationStatus === 'in_progress' ? 'running'
  : props.state.generationStatus === 'platform_queued' ? 'queued' : 'all')

function filterCount(key: CountKey) {
  return formatBusinessNumber(props.state.generationSummary?.[key])
}

function selectFilter(key: FilterKey) {
  if (key === activeFilter.value) return
  const { state } = props
  if (key === 'downloadable') return state.selectGenerationDownloadable(true)
  if (key === 'unfinished') return state.selectGenerationUnfinished(true)
  return state.selectGenerationStatus(key === 'running' ? 'in_progress' : key === 'queued' ? 'platform_queued' : '')
}

const processingStatuses = new Set(['reserved', 'submitting', 'pending', 'queued', 'platform_queued', 'running', 'processing', 'in_progress', 'settlement_pending'])
function canSave(task: Generation) {
  return task.type !== 'text' && task.download_available && (!task.result_state || task.result_state === 'available')
}
function canRefresh(task: Generation) { return processingStatuses.has(task.status) || task.status === 'submit_unknown' }
function canReadText(task: Generation) {
  return task.type === 'text' && !!task.async_text && task.status !== 'platform_queued' && task.result_state === 'available' && asyncTextDelivered(task)
}
function typeLabel(type: Generation['type']) { return ({ text: '文字', image: '图片', video: '视频' })[type] }
function resultLabel(task: Generation) {
  if (canSave(task)) return '可下载'
  if (task.result_state === 'expired') return '结果已过期'
  if (canReadText(task)) return '可查看正文'
  if (task.type === 'text' && task.async_text && task.result_state === 'unavailable') return '正文不可读取'
  if (task.delivery_status === 'closed' || task.delivery_status === 'unconfirmed') return taskDeliveryLabel(task.delivery_status)
  if (task.delivery_status === 'failed') return '暂无可下载结果'
  if (task.status === 'submit_unknown') return '结果待确认'
  if (task.status === 'failed' || task.status === 'expired') return '暂无可下载结果'
  if (task.result_state === 'pending' || task.delivery_status === 'pending' || (!task.result_state && processingStatuses.has(task.status))) return '等待结果'
  return '暂无可下载结果'
}

const textResult = shallowRef<AsyncTextResult | null>(null)
const textState = shallowRef<'idle' | 'loading' | 'error' | 'expired'>('idle')
let textRequest: AbortController | null = null
let textExpiry: ReturnType<typeof setTimeout> | undefined
function clearTextResult() {
  textRequest?.abort()
  textRequest = null
  clearTimeout(textExpiry)
  textResult.value = null
  textState.value = 'idle'
}
async function loadTextResult() {
  const task = props.state.selectedGeneration
  if (!task || !canReadText(task) || textRequest || textResult.value || textState.value === 'expired') return
  const request = new AbortController()
  textRequest = request
  textState.value = 'loading'
  try {
    const result = await props.state.api.asyncGenerationText(task.id, request.signal)
    if (textRequest !== request) return
    if (result.task_id !== task.id || typeof result.text !== 'string' || !Number.isFinite(Date.parse(result.expires_at))) throw new Error('Invalid result')
    const remaining = Date.parse(result.expires_at) - Date.now()
    if (remaining <= 0) { textState.value = 'expired'; return }
    textResult.value = result
    const checkExpiry = () => {
      const wait = Date.parse(result.expires_at) - Date.now()
      if (wait > 0) textExpiry = setTimeout(checkExpiry, Math.min(wait, 2_147_483_647))
      else { textResult.value = null; textState.value = 'expired' }
    }
    checkExpiry()
    textState.value = 'idle'
  } catch (error) {
    if (textRequest === request) textState.value = error instanceof ApiError && error.status === 410 ? 'expired' : 'error'
  } finally {
    if (textRequest === request) textRequest = null
  }
}
watch([
  () => props.state.selectedGeneration?.id,
  () => props.state.selectedGeneration?.result_expires_at,
  () => !!props.state.selectedGeneration && canReadText(props.state.selectedGeneration),
], clearTextResult, { flush: 'sync' })
onScopeDispose(clearTextResult)
function chargedWithoutDelivery(task: Generation) {
  const actual = task.actual_charged_points ?? ''
  return !!task.delivery_status && task.delivery_status !== 'delivered' && !canSave(task) && task.result_state !== 'expired' &&
    /^\d+(?:\.\d+)?$/.test(actual) && /[1-9]/.test(actual)
}

const preview = shallowRef<{ url: string; blob: Blob } | null>(null)
const previewMetadata = shallowRef<GenerationDetails>()
const previewState = shallowRef<'idle' | 'loading' | 'ready' | 'error'>('idle')
const generationDetails = computed(() => ({ ...previewMetadata.value, ...props.state.selectedGeneration?.details }))
let previewRequest: AbortController | null = null
function clearPreview() {
  previewRequest?.abort()
  previewRequest = null
  if (preview.value) URL.revokeObjectURL(preview.value.url)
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
    const blob = await (task.type === 'image'
      ? state.api.generationImage(task.id, request.signal)
      : state.api.generationVideo(task.id, request.signal))
    if (previewRequest !== request) return
    preview.value = { blob, url: URL.createObjectURL(blob) }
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
    <div class="task-filters" :class="{ 'with-queue': supportsQueue }" data-workspace-reveal="surface" role="group" aria-label="按任务结果筛选" :aria-busy="state.busy">
      <button v-for="filter in filters" :key="filter.key" type="button" class="filter-button"
        :aria-pressed="activeFilter === filter.key" :disabled="state.busy" @click="selectFilter(filter.key)">
        <span class="filter-label">{{ filter.label }}</span>
        <strong class="filter-count">{{ filterCount(filter.countKey) }}</strong>
      </button>
    </div>
    <a-card class="task-card" title="任务记录">
       <div class="task-toolbar" data-workspace-reveal="filters">
        <div class="task-toolbar-filters">
          <div class="task-field">
            <label class="muted" for="generation-type-filter">任务类型</label>
            <a-select id="generation-type-filter" class="generation-type-select" :value="state.generationType" :disabled="state.busy" @change="state.selectGenerationType">
              <a-select-option value="">全部</a-select-option>
              <a-select-option v-if="supportsQueue" value="text">文本</a-select-option>
              <a-select-option value="image">图片</a-select-option>
              <a-select-option value="video">视频</a-select-option>
            </a-select>
          </div>
        </div>
        <span class="muted">页面可见时每 5 秒更新<template v-if="state.generationLastChecked"> · 最近检查：{{ state.formatTime(state.generationLastChecked) }}</template></span>
      </div>
       <a-table class="user-task-table" table-layout="fixed" :data-source="state.generations" :loading="state.busy" :pagination="false" row-key="id" :scroll="{ x: 732 }">
        <template #emptyText>暂无匹配任务</template>
        <a-table-column key="model" title="模型与类型" :width="236">
          <template #default="{ record }">
            <strong class="model-label row-model"><ModelIcon :model-id="record.model_id || record.model" :upstream="record.icon" /><span class="task-cell-ellipsis" :title="state.publicText(record.model, 120)">{{ state.publicText(record.model, 120) }}</span></strong>
            <div class="row-secondary"><a-tag>{{ typeLabel(record.type) }}</a-tag></div>
          </template>
        </a-table-column>
        <a-table-column key="created" title="创建时间" :width="146"><template #default="{ record }"><span class="task-cell-ellipsis" :title="state.formatTime(record.created_at)">{{ state.formatTime(record.created_at) }}</span></template></a-table-column>
        <a-table-column key="status" title="进度 / 最后更新" :width="190">
          <template #default="{ record }">
            <GenerationProgress :task="record" />
            <a-tag v-if="taskSettlementLabel(record) !== '—'" class="row-secondary">{{ taskSettlementLabel(record) }}</a-tag>
            <div class="muted row-secondary task-cell-ellipsis" :title="state.formatTime(record.updated_at)">{{ state.formatTime(record.updated_at) }}</div>
          </template>
        </a-table-column>
         <a-table-column key="actions" title="结果操作" fixed="right" :width="154">
          <template #default="{ record }">
            <div class="row-actions">
                <TableAction :label="canSave(record) ? '查看预览' : '查看详情'" :text="canSave(record) ? '预览' : '详情'" tone="view" :disabled="state.busy" @click="state.viewGeneration(record.id)" />
               <TableAction v-if="canSave(record)" label="下载结果" text="下载" :disabled="state.busy" @click="state.downloadGeneration(record)" />
                <TableAction v-else-if="canRefresh(record)" label="刷新任务状态" text="刷新" :disabled="state.busy" @click="state.refreshGenerationProgress(record)" />
            </div>
             <div class="muted row-secondary result-note">{{ chargedWithoutDelivery(record) ? '已扣费 · ' : '' }}{{ resultLabel(record) }}</div>
          </template>
        </a-table-column>
      </a-table>
      <a-button v-if="state.generationCursor" class="more" :disabled="state.busy" @click="state.nextGenerations">加载更多</a-button>
    </a-card>

    <a-modal :open="!!state.selectedGeneration" title="任务详情" :footer="null" :width="640" @cancel="state.selectedGeneration = null">
      <template v-if="state.selectedGeneration">
        <section class="result-panel" aria-labelledby="generation-result-title">
          <div class="result-heading">
            <h3 id="generation-result-title">生成结果</h3>
            <a-tag :color="textState !== 'expired' && (canSave(state.selectedGeneration) || canReadText(state.selectedGeneration)) ? 'green' : 'default'">{{ textState === 'expired' ? '结果已过期' : resultLabel(state.selectedGeneration) }}</a-tag>
          </div>
           <GenerationProgress class="detail-progress" :task="state.selectedGeneration" />
           <a-alert v-if="chargedWithoutDelivery(state.selectedGeneration)" class="delivery-notice" type="warning" show-icon
             message="此任务已有实扣积分，但尚未交付结果。" />
           <p v-if="queueFailureReason(state.selectedGeneration)" class="muted result-expiry">{{ queueFailureReason(state.selectedGeneration) }}</p>
           <p v-if="asyncSubmissionTimeoutNote(state.selectedGeneration)" class="muted result-expiry">{{ asyncSubmissionTimeoutNote(state.selectedGeneration) }}</p>
          <p v-if="state.selectedGeneration.result_expires_at && (canSave(state.selectedGeneration) || canReadText(state.selectedGeneration) || state.selectedGeneration.result_state === 'expired')" class="muted result-expiry">
            {{ state.selectedGeneration.result_state === 'expired' || textState === 'expired' ? '过期时间' : state.selectedGeneration.type === 'text' ? '可查看至' : '可下载至' }}：{{ state.formatTime(state.selectedGeneration.result_expires_at) }}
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
          <template v-else-if="state.selectedGeneration.type === 'text' && state.selectedGeneration.async_text">
            <pre v-if="textResult" class="text-result" tabindex="0" aria-label="生成正文">{{ textResult.text }}</pre>
            <p v-else-if="textState === 'error'" class="muted text-result-feedback" role="status">暂时无法读取正文。可以重试读取，无需重新生成。</p>
            <p v-else-if="textState === 'expired' || state.selectedGeneration.result_state === 'expired'" class="muted result-expiry">正文已超过保留期限，无法读取。</p>
            <div v-if="canReadText(state.selectedGeneration) && !textResult && textState !== 'expired'" class="detail-actions text-result-actions">
              <a-button type="primary" :loading="textState === 'loading'" @click="loadTextResult">{{ textState === 'error' ? '重试读取正文' : '读取完整正文' }}</a-button>
            </div>
          </template>
          <p v-else-if="state.selectedGeneration.result_state === 'expired'" class="muted result-expiry">结果已超过下载有效期，无法预览或下载。</p>
          <div v-if="canSave(state.selectedGeneration) || canRefresh(state.selectedGeneration)" class="detail-actions">
            <a-button v-if="canSave(state.selectedGeneration)" type="primary" :disabled="state.busy || previewState === 'loading'" @click="state.downloadGeneration(state.selectedGeneration, preview?.blob)"><template #icon><DownloadOutlined /></template>下载结果</a-button>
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
          <a-descriptions-item label="账务状态">
            {{ taskSettlementLabel(state.selectedGeneration) }}
            <div v-if="taskSettlementReason(state.selectedGeneration.settlement_status)" class="muted">{{ taskSettlementReason(state.selectedGeneration.settlement_status) }}</div>
            <div v-if="state.selectedGeneration.upstream_bill_verified === true" class="muted">账单已复核。</div>
          </a-descriptions-item>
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
             <a-descriptions-item v-if="state.selectedGeneration.due_points != null || state.selectedGeneration.settlement_status === 'pending'" label="待扣积分">{{ state.formatPoints(state.selectedGeneration.due_points) }}</a-descriptions-item>
          </a-descriptions>
        </details>
      </template>
    </a-modal>
  </div>
</template>

<style scoped>
.task-filters { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 10px; margin-bottom: var(--pro-section-gap, 20px); }
.task-filters.with-queue { grid-template-columns: repeat(5, minmax(0, 1fr)); }
.filter-button { display: grid; grid-template-columns: minmax(0, 1fr); align-content: center; justify-items: start; gap: 4px; min-height: 88px; padding: 12px 16px; border: 1px solid var(--pro-line); border-radius: 10px; background: var(--pro-surface); color: var(--pro-text); font: inherit; text-align: start; overflow-wrap: anywhere; cursor: pointer; }
.filter-count { font-size: 24px; line-height: 1.2; font-variant-numeric: tabular-nums; }
.filter-button:hover:not(:disabled), .filter-button[aria-pressed='true'] { border-color: var(--pro-primary); background: var(--pro-tint); color: var(--pro-primary); }
.filter-button[aria-pressed='true'] { font-weight: 600; }
.filter-button:focus-visible { outline: 2px solid var(--pro-primary); outline-offset: 2px; }
.filter-button:disabled { cursor: wait; }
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
.text-result { margin: 14px 0 0; padding: 12px; max-block-size: min(45vh, 420px); overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; }
.text-result-feedback { margin-block: 14px 0; }
.text-result-actions { margin-top: 14px; }
.task-parameters { margin-top: 16px; }
.task-parameters h3 { margin: 0 0 8px; font-size: 14px; }
.billing-details { margin-top: 14px; }
.billing-details summary { color: var(--pro-muted); cursor: pointer; }
.billing-details :deep(.ant-descriptions) { margin-top: 8px; }
@media (max-width: 600px) {
  .task-filters, .task-filters.with-queue { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .task-toolbar-filters, .task-field { width: 100%; }
  .task-field label { min-width: 64px; }
  .task-field .ant-select { flex: 1; }
}
</style>
