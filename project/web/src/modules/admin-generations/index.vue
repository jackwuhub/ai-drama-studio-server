<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { formatActualCharge, refundablePoints } from '../../api/client'
import type { AdminGeneration, AdminMediaDetail } from '../../api/types'
import ModelIcon from '../../components/ModelIcon.vue'
import BusinessDatePicker from '../../components/BusinessDatePicker.vue'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
import GenerationParameters from '../generations/GenerationParameters.vue'
import { generationStatusLabel, taskSettlementLabel } from '../generations/status'
import GenerationFlow from './GenerationFlow.vue'
const props = defineProps<{ state: WorkspaceState; filterTarget?: HTMLElement | null }>()

const inlineFilters = ref<HTMLElement | null>(null)
const inlineType = ref<HTMLElement | null>(null)
const inlineStatus = ref<HTMLElement | null>(null)
const headerFilters = ref<HTMLElement | null>(null)
const filterShortcut = ref(false)
let filterFrame = 0
let filterObserver: ResizeObserver | undefined
async function updateFilterShortcut() {
  const header = props.filterTarget?.closest('header')
  if (!header || !inlineType.value || !inlineStatus.value) return
  const boundary = header.getBoundingClientRect().bottom
  const origins = [inlineType.value.getBoundingClientRect(), inlineStatus.value.getBoundingClientRect()]
  const visible = origins.every(origin => origin.bottom <= boundary)
  if (visible === filterShortcut.value) return
  filterShortcut.value = visible
  if (!visible || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
  await nextTick()
  if (!filterShortcut.value) return
  headerFilters.value?.querySelectorAll<HTMLElement>('.task-quick-filter').forEach((control, index) => {
    const origin = origins[index]
    if (!origin || typeof control.animate !== 'function') return
    const end = control.getBoundingClientRect()
    const x = origin.left + (origin.width - end.width) / 2 - end.left
    const y = Math.max(origin.top, boundary) - end.top
    control.animate([{ transform: `translate(${x}px, ${y}px) scale(.92)`, opacity: .35 }, { transform: 'translate(0, 0)', opacity: 1 }], {
      duration: 270, easing: 'cubic-bezier(.22,.8,.3,1)',
    })
  })
}
function scheduleFilterShortcut() {
  if (!filterFrame) filterFrame = requestAnimationFrame(() => {
    filterFrame = 0
    updateFilterShortcut()
  })
}
onMounted(() => {
  if (typeof window === 'undefined' || typeof requestAnimationFrame !== 'function') return
  window.addEventListener('scroll', scheduleFilterShortcut, { passive: true })
  window.addEventListener('resize', scheduleFilterShortcut)
  if (typeof ResizeObserver !== 'undefined' && inlineFilters.value) {
    filterObserver = new ResizeObserver(scheduleFilterShortcut)
    filterObserver.observe(inlineFilters.value)
    if (inlineFilters.value.parentElement) filterObserver.observe(inlineFilters.value.parentElement)
  }
  scheduleFilterShortcut()
})
onBeforeUnmount(() => {
  filterObserver?.disconnect()
  if (typeof window === 'undefined') return
  window.removeEventListener('scroll', scheduleFilterShortcut)
  window.removeEventListener('resize', scheduleFilterShortcut)
  if (filterFrame) cancelAnimationFrame(filterFrame)
})
async function submitFilters() {
  if (props.state.busy) return
  await props.state.applyAdminGenerationFilters(props.state.adminGenerationFilters.status ?? '')
  await nextTick()
  if (props.filterTarget) scheduleFilterShortcut()
}

const types: Record<string, string> = { text: '文本', image: '图片', video: '视频' }
const taskStatuses = ['reserved', 'submitting', 'queued', 'running', 'submit_unknown', 'settlement_pending', 'succeeded', 'failed']
const quickTypes = [{ value: '', label: '全部类型' }, ...Object.entries(types).map(([value, label]) => ({ value, label }))]
const quickStatuses = [{ value: '', label: '全部状态' }, ...taskStatuses.map(value => ({ value, label: generationStatusLabel(value) }))]
function changeQuickType(value: unknown) {
  if (value === '' || value === 'text' || value === 'image' || value === 'video') {
    void props.state.applyAdminGenerationQuickFilter({ type: value })
  }
}
function changeQuickStatus(value: unknown) {
  if (typeof value === 'string' && (!value || taskStatuses.includes(value))) void props.state.applyAdminGenerationQuickFilter({ status: value })
}
function adminStatusLabel(task: Pick<AdminGeneration, 'status'>) {
  return generationStatusLabel(task.status === 'expired' ? 'failed' : task.status)
}
const terminalReasonLabels: Record<string, string> = {
  operator_closed: '运营结束', submit_timeout_unconfirmed: '超时未确认', legacy_expired: '历史任务已结束',
}
function canClose(task: AdminGeneration) {
  return task.status === 'submit_unknown' && !task.status_reason && taskSettlementLabel(task) === '—'
}
// The wire field name is historical; this project's AiCost amounts are RMB.
function upstreamNetCost(task: AdminGeneration) { return props.state.formatPoints(task.upstream_net_usd) }
const refundTask = ref<AdminGeneration | null>(null)
const inspectedTask = ref<AdminGeneration | null>(null)
const mediaDetail = ref<AdminMediaDetail | null>(null)
const mediaDetailState = ref<'idle' | 'loading' | 'ready' | 'error'>('idle')
let detailRequest: AbortController | null = null
function closeSummary() {
  detailRequest?.abort()
  detailRequest = null
  inspectedTask.value = null
  mediaDetail.value = null
  mediaDetailState.value = 'idle'
}
async function inspectTask(task: AdminGeneration) {
  closeSummary()
  inspectedTask.value = task
  if (task.type === 'text') return
  const request = new AbortController()
  detailRequest = request
  mediaDetailState.value = 'loading'
  try {
    const detail = await props.state.api.adminMediaDetail(task.id, request.signal)
    if (detailRequest === request) {
      mediaDetail.value = detail
      mediaDetailState.value = 'ready'
    }
  } catch {
    if (detailRequest === request) mediaDetailState.value = 'error'
  } finally {
    if (detailRequest === request) detailRequest = null
  }
}
onBeforeUnmount(closeSummary)
const refundReason = ref('')
const reasonLength = computed(() => [...refundReason.value.trim()].length)
const refundAmount = computed(() => refundTask.value ? refundablePoints(refundTask.value.actual_charged_points, refundTask.value.refunded_points) : '0')
function openRefund(task: AdminGeneration) {
  refundReason.value = ''
  refundTask.value = task
}
function closeRefund() { if (!props.state.busy) refundTask.value = null }
async function confirmRefund() {
  if (!refundTask.value || refundAmount.value === '0' || !reasonLength.value || reasonLength.value > 256) return
  if (await props.state.refundAdminGeneration(refundTask.value.id, refundReason.value.trim())) refundTask.value = null
}
const taskToClose = ref<AdminGeneration | null>(null)
const closeReason = ref('')
const closeReasonLength = computed(() => [...closeReason.value.trim()].length)
const closeReasonValid = computed(() => closeReasonLength.value > 0 && closeReasonLength.value <= 256)
function openClose(task: AdminGeneration) {
  if (!canClose(task) || props.state.busy) return
  props.state.alert = ''
  closeReason.value = ''
  taskToClose.value = task
}
function dismissClose() {
  if (props.state.busy) return
  taskToClose.value = null
  closeReason.value = ''
}
async function confirmClose() {
  if (!taskToClose.value || !canClose(taskToClose.value) || !closeReasonValid.value || props.state.busy) return
  if (await props.state.closeAdminGeneration(taskToClose.value.id, closeReason.value.trim())) dismissClose()
}
</script>
<template>
  <GenerationFlow :counts="state.adminGenerationCounts" :busy="state.busy" @refresh="state.refreshAdminGenerations" />
  <a-card title="生成任务运营列表" class="task-card operator-glass-task-card">
  <p class="muted task-note">列表仅显示任务摘要；可查看完整编号、账务明细和已记录的媒体参数，不提供生成结果下载。</p>
  <div ref="inlineFilters" class="task-filter-anchor">
   <a-form layout="vertical" class="filter-form" @submit.prevent="submitFilters">
    <a-row :gutter="12" align="bottom">
      <a-col :xs="24" :sm="12" :xl="3"><a-form-item label="用户名（精确匹配）"><a-input v-model:value="state.adminGenerationFilters.username" maxlength="32" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item v-if="state.adminGenerationFilters.offering_id !== undefined" label="模型配置 UUID（精确匹配）"><a-input v-model:value="state.adminGenerationFilters.offering_id" allow-clear maxlength="36" /></a-form-item><a-form-item v-else label="模型 ID（精确匹配）"><a-input v-model:value="state.adminGenerationFilters.model_id" allow-clear maxlength="160" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="3"><div ref="inlineType"><a-form-item label="类型"><a-select v-model:value="state.adminGenerationFilters.type" :options="quickTypes" /></a-form-item></div></a-col>
        <a-col :xs="24" :sm="12" :xl="3"><div ref="inlineStatus"><a-form-item label="状态"><a-select v-model:value="state.adminGenerationFilters.status" aria-label="任务状态" :options="quickStatuses" /></a-form-item></div></a-col>
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="开始时间（UTC+8，含）"><BusinessDatePicker v-model:value="state.adminGenerationFilters.from" show-time format="YYYY-MM-DD HH:mm:ss" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="结束时间（UTC+8，不含）"><BusinessDatePicker v-model:value="state.adminGenerationFilters.to" show-time format="YYYY-MM-DD HH:mm:ss" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="3"><a-form-item><a-button type="primary" html-type="submit" :loading="state.busy">查询</a-button></a-form-item></a-col>
    </a-row>
  </a-form>
  </div>
  <a-table class="task-table" size="small" table-layout="fixed" :data-source="state.adminGenerations" :loading="state.busy" :pagination="false" row-key="id" :scroll="{ x: 1120 }">
    <template #emptyText>暂无匹配任务</template>
    <a-table-column key="username" title="用户" :width="136"><template #default="{ record }"><span class="cell-ellipsis" :title="record.username">{{ record.username || '—' }}</span></template></a-table-column>
    <a-table-column key="model" title="模型" :width="260">
      <template #default="{ record }">
        <span v-if="record.model || record.model_id" class="model-identity">
          <ModelIcon :model-id="record.model_id || record.model" :upstream="record.icon" />
          <span class="cell-ellipsis" :title="record.model || record.model_id">{{ record.model || record.model_id }}</span>
        </span>
        <span v-else>—</span>
      </template>
    </a-table-column>
    <a-table-column key="type" title="类型" :width="64"><template #default="{ record }">{{ types[record.type] ?? record.type }}</template></a-table-column>
    <a-table-column key="status" title="状态" :width="120"><template #default="{ record }">
      {{ adminStatusLabel(record) }}
      <div v-if="taskSettlementLabel(record) !== '—'" class="muted">{{ taskSettlementLabel(record) }}</div>
    </template></a-table-column>
    <a-table-column key="actual_charged_points" title="实扣积分" align="right" :width="116"><template #default="{ record }"><span class="cell-ellipsis number" :title="formatActualCharge(record)">{{ formatActualCharge(record) }}</span></template></a-table-column>
    <a-table-column key="upstream_net_cost" title="上游净成本（元）" align="right" :width="132"><template #default="{ record }"><span class="cell-ellipsis number" :title="upstreamNetCost(record)">{{ upstreamNetCost(record) }}</span></template></a-table-column>
    <a-table-column key="created_at" title="创建时间" :width="146"><template #default="{ record }"><span class="cell-ellipsis number" :title="state.formatTime(record.created_at)">{{ state.formatTime(record.created_at) }}</span></template></a-table-column>
    <a-table-column key="actions" title="操作" fixed="right" :width="146"><template #default="{ record }">
      <a-space size="small">
        <a-button type="link" size="small" class="summary-link" @click="inspectTask(record)">查看摘要</a-button>
        <a-button v-if="canClose(record)" type="link" size="small" danger class="summary-link" :disabled="state.busy" @click="openClose(record)">结束任务</a-button>
      </a-space>
    </template></a-table-column>
  </a-table>
  <a-button v-if="state.adminGenerationCursor" class="more" :disabled="state.busy" @click="state.nextAdminGenerations">加载更多</a-button>
  </a-card>
  <a-drawer title="任务摘要" :open="!!inspectedTask" width="min(100vw, 520px)" @close="closeSummary">
    <template v-if="inspectedTask">
      <dl class="task-summary">
        <dt>任务 ID</dt><dd><code>{{ inspectedTask.id }}</code></dd>
        <dt>用户</dt><dd>{{ inspectedTask.username }}</dd>
        <dt>模型</dt>
        <dd>
          <span v-if="inspectedTask.model || inspectedTask.model_id" class="model-identity">
            <ModelIcon :model-id="inspectedTask.model_id || inspectedTask.model" :upstream="inspectedTask.icon" />
            <span>
              {{ inspectedTask.model || inspectedTask.model_id }}
              <code v-if="inspectedTask.model && inspectedTask.model_id && inspectedTask.model_id !== inspectedTask.model" class="summary-model-id">{{ inspectedTask.model_id }}</code>
            </span>
          </span>
          <span v-else>—</span>
        </dd>
        <dt>状态</dt><dd>{{ adminStatusLabel(inspectedTask) }}</dd>
        <template v-if="inspectedTask.status_reason && terminalReasonLabels[inspectedTask.status_reason]">
          <dt>失败原因</dt><dd>{{ terminalReasonLabels[inspectedTask.status_reason] }}</dd>
        </template>
        <dt>计费状态</dt><dd>{{ taskSettlementLabel(inspectedTask) }}</dd>
        <template v-if="inspectedTask.status_reason === 'response_incomplete'">
          <dt>状态原因</dt><dd>响应不完整：已有上游请求号，但未保存完整响应；不代表未扣费，请勿直接重试。</dd>
        </template>
        <dt>创建时间</dt><dd>{{ state.formatTime(inspectedTask.created_at) }}</dd>
        <dt>已退积分</dt><dd>{{ state.formatPoints(inspectedTask.refunded_points) }}</dd>
        <dt>实扣积分</dt><dd>{{ formatActualCharge(inspectedTask) }}</dd>
        <dt>预占积分</dt><dd>{{ state.formatPoints(inspectedTask.reserved_points) }}</dd>
        <dt>待扣积分</dt><dd>{{ state.formatPoints(taskSettlementLabel(inspectedTask) === '待结算' ? inspectedTask.due_points : null) }}</dd>
        <dt>上游净成本（元）</dt><dd>{{ upstreamNetCost(inspectedTask) }}</dd>
        <dt>上游原始消耗（元）</dt><dd>{{ state.formatPoints(inspectedTask.upstream_consume_raw) }}</dd>
        <dt>上游原始退款（元）</dt><dd>{{ state.formatPoints(inspectedTask.upstream_refund_raw) }}</dd>
      </dl>
      <section v-if="inspectedTask.type !== 'text'" class="summary-media" aria-label="媒体参数">
        <GenerationParameters v-if="mediaDetailState === 'ready'" :type="inspectedTask.type" :details="mediaDetail?.details" />
        <p v-else-if="mediaDetailState === 'loading'" class="muted" role="status">正在读取媒体参数…</p>
        <div v-else-if="mediaDetailState === 'error'" role="status">
          <span class="muted">暂时无法读取媒体参数。</span>
          <a-button type="link" size="small" @click="inspectTask(inspectedTask)">重试</a-button>
        </div>
      </section>
      <a-button v-if="inspectedTask.refundable" :disabled="state.busy" @click="openRefund(inspectedTask); closeSummary()">退还积分</a-button>
    </template>
  </a-drawer>
  <a-modal :open="!!taskToClose" title="结束任务" ok-text="确认结束" cancel-text="取消" :confirm-loading="state.busy"
    :ok-button-props="{ danger: true, disabled: !closeReasonValid || state.busy }" :cancel-button-props="{ disabled: state.busy }"
    :mask-closable="false" :closable="!state.busy" :keyboard="!state.busy" @ok="confirmClose" @cancel="dismissClose">
    <template v-if="taskToClose">
      <p>此操作仅结束平台任务，保留任务历史，不会取消上游请求、退回上游费用或新增用户扣费。</p>
      <p class="muted">任务 ID：{{ taskToClose.id }}</p>
      <a-form layout="vertical"><a-form-item label="结束原因（必填，最多 256 字）" html-for="generation-close-reason" required
        :validate-status="closeReasonLength > 256 ? 'error' : undefined" :help="closeReasonLength > 256 ? '结束原因不能超过 256 字' : undefined">
        <a-textarea id="generation-close-reason" v-model:value="closeReason" :rows="3" :disabled="state.busy" />
      </a-form-item></a-form>
      <a-alert v-if="state.alert" :message="state.alert" type="error" show-icon />
    </template>
  </a-modal>
  <Teleport v-if="filterTarget && filterShortcut" :to="filterTarget">
    <div ref="headerFilters" class="task-header-filters" role="group" aria-label="任务快捷筛选">
      <a-select class="task-quick-filter" size="small" aria-label="快捷筛选任务类型" :value="state.adminGenerationAppliedType" :options="quickTypes" :disabled="state.busy" @change="changeQuickType" />
      <a-select class="task-quick-filter" size="small" aria-label="快捷筛选任务状态" :value="state.adminGenerationStatus" :options="quickStatuses" :disabled="state.busy" @change="changeQuickStatus" />
    </div>
  </Teleport>
  <a-modal :open="!!refundTask" title="退还积分" ok-text="确认退还" cancel-text="取消" :confirm-loading="state.busy"
    :ok-button-props="{ disabled: !reasonLength || reasonLength > 256 || refundAmount === '0' }"
    :cancel-button-props="{ disabled: state.busy }" :mask-closable="false" @ok="confirmRefund" @cancel="closeRefund">
    <template v-if="refundTask">
      <p>将此任务尚未退还的 <strong :title="refundAmount">{{ formatBusinessNumber(refundAmount) }}</strong> 积分退回用户 <strong>{{ refundTask.username }}</strong> 的钱包。已生成的结果不受影响。</p>
      <p class="muted">任务 ID：{{ refundTask.id }}</p>
      <a-form layout="vertical"><a-form-item label="退还原因（必填，最多 256 字）" html-for="generation-refund-reason">
        <a-textarea id="generation-refund-reason" v-model:value="refundReason" :rows="3" :disabled="state.busy" />
      </a-form-item></a-form>
      <a-alert v-if="state.alert" :message="state.alert" type="error" show-icon />
    </template>
  </a-modal>
</template>

<style scoped>
.task-card { min-width: 0; }
.task-filter-anchor { display: flow-root; }
.task-header-filters { display: flex; gap: 6px; }
.task-quick-filter { width: 104px; }
@media (max-width: 560px) {
  .task-quick-filter { width: 82px; }
}
.task-note { margin: 0 0 16px; }
.task-table :deep(.ant-table-thead > tr > th), .task-table :deep(.ant-table-tbody > tr > td) { white-space: nowrap; vertical-align: middle; }
.model-identity { display: flex; align-items: center; gap: 8px; min-width: 0; }
.cell-ellipsis { display: block; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.number { font-variant-numeric: tabular-nums; }
.summary-link { padding-inline: 0; }
.task-summary { display: grid; grid-template-columns: minmax(105px, 1fr) minmax(0, 2fr); margin: 0 0 20px; }
.task-summary dt, .task-summary dd { margin: 0; padding-block: 8px; border-bottom: 1px solid var(--pro-line); }
.task-summary dd { overflow-wrap: anywhere; }
.summary-model-id { display: block; }
.summary-media { margin-bottom: 20px; }
</style>
