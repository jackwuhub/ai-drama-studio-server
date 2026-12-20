<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { formatActualCharge, refundablePoints } from '../../api/client'
import type { AdminGeneration, AdminMediaDetail, AdminOverviewStats } from '../../api/types'
import EChart from '../../components/EChart.vue'
import ModelIcon from '../../components/ModelIcon.vue'
import BusinessDatePicker from '../../components/BusinessDatePicker.vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { generationStatusTrend } from '../admin-overview/charts'
import { availableHistory } from '../admin-overview/presentation'
import GenerationParameters from '../generations/GenerationParameters.vue'
import { generationStatusLabel, generationStatusOptions } from '../generations/status'
const props = defineProps<{ state: WorkspaceState }>()

const selectedStatus = ref(props.state.adminGenerationStatus)
watch(() => props.state.adminGenerationStatus, status => { selectedStatus.value = status })
const history = ref<AdminOverviewStats | null>(null)
const trendLoading = ref(true)
const trendError = ref(false)
const trendOption = computed(() => generationStatusTrend(history.value?.trend ?? [], history.value?.generated_at))
const trendRequest = new AbortController()
onMounted(async () => {
  try {
    history.value = availableHistory(await props.state.api.adminOverview(7, trendRequest.signal))
  } catch {
    if (!trendRequest.signal.aborted) trendError.value = true
  } finally {
    trendLoading.value = false
  }
})
onBeforeUnmount(() => trendRequest.abort())

const types: Record<string, string> = { text: '文本', image: '图片', video: '视频' }
function adminStatusLabel(task: Pick<AdminGeneration, 'status' | 'status_reason'>) {
  return task.status === 'expired' && task.status_reason === 'operator_closed' ? '运营已结束' : generationStatusLabel(task.status)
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
  if (task.status !== 'submit_unknown' || props.state.busy) return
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
  if (taskToClose.value?.status !== 'submit_unknown' || !closeReasonValid.value || props.state.busy) return
  if (await props.state.closeAdminGeneration(taskToClose.value.id, closeReason.value.trim())) dismissClose()
}
</script>
<template>
  <a-card title="近 7 天任务趋势" class="trend-card" :aria-busy="trendLoading">
    <p class="muted task-note">按任务创建日期统计（上海时间），截至最近一次统计批次，不受下方筛选影响。</p>
    <EChart v-if="trendOption" :option="trendOption" label="近 7 天任务趋势：已完成、失败、提交待确认、待结算" :height="236" />
    <p v-else class="muted" role="status">{{ trendLoading ? '正在读取任务趋势…' : trendError ? '暂时无法读取任务趋势。' : '暂无可用的任务趋势。' }}</p>
  </a-card>
  <a-card title="生成任务运营列表" class="task-card"><p class="muted task-note">列表仅显示任务摘要；可查看完整编号、账务明细和已记录的媒体参数，不提供生成结果下载。</p>
  <a-form layout="vertical" class="filter-form" @submit.prevent="state.applyAdminGenerationFilters(selectedStatus)">
    <a-row :gutter="12" align="bottom">
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="用户名（精确匹配）"><a-input v-model:value="state.adminGenerationFilters.username" maxlength="32" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="模型 ID（精确匹配）"><a-input v-model:value="state.adminGenerationFilters.model_id" allow-clear maxlength="160" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="3"><a-form-item label="类型"><a-select v-model:value="state.adminGenerationFilters.type"><a-select-option value="">全部</a-select-option><a-select-option value="text">文本</a-select-option><a-select-option value="image">图片</a-select-option><a-select-option value="video">视频</a-select-option></a-select></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="3"><a-form-item label="状态"><a-select v-model:value="selectedStatus" aria-label="任务状态" :options="generationStatusOptions" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="开始时间（UTC+8，含）"><BusinessDatePicker v-model:value="state.adminGenerationFilters.from" show-time format="YYYY-MM-DD HH:mm:ss" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="结束时间（UTC+8，不含）"><BusinessDatePicker v-model:value="state.adminGenerationFilters.to" show-time format="YYYY-MM-DD HH:mm:ss" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="2"><a-form-item><a-button type="primary" html-type="submit" :loading="state.busy">筛选任务</a-button></a-form-item></a-col>
    </a-row>
  </a-form>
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
    </template></a-table-column>
    <a-table-column key="actual_charged_points" title="实扣积分" align="right" :width="116"><template #default="{ record }"><span class="cell-ellipsis number" :title="formatActualCharge(record)">{{ formatActualCharge(record) }}</span></template></a-table-column>
    <a-table-column key="upstream_net_cost" title="上游净成本（元）" align="right" :width="132"><template #default="{ record }"><span class="cell-ellipsis number" :title="upstreamNetCost(record)">{{ upstreamNetCost(record) }}</span></template></a-table-column>
    <a-table-column key="created_at" title="创建时间" :width="146"><template #default="{ record }"><span class="cell-ellipsis number" :title="state.formatTime(record.created_at)">{{ state.formatTime(record.created_at) }}</span></template></a-table-column>
    <a-table-column key="actions" title="操作" fixed="right" :width="146"><template #default="{ record }">
      <a-space size="small">
        <a-button type="link" size="small" class="summary-link" @click="inspectTask(record)">查看摘要</a-button>
        <a-button v-if="record.status === 'submit_unknown'" type="link" size="small" danger class="summary-link" :disabled="state.busy" @click="openClose(record)">结束任务</a-button>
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
        <template v-if="inspectedTask.status_reason === 'response_incomplete'">
          <dt>状态原因</dt><dd>响应不完整：已有上游请求号，但未保存完整响应；不代表未扣费，请勿直接重试。</dd>
        </template>
        <dt>创建时间</dt><dd>{{ state.formatTime(inspectedTask.created_at) }}</dd>
        <dt>已退积分</dt><dd>{{ state.formatPoints(inspectedTask.refunded_points) }}</dd>
        <dt>实扣积分</dt><dd>{{ formatActualCharge(inspectedTask) }}</dd>
        <dt>预占积分</dt><dd>{{ state.formatPoints(inspectedTask.reserved_points) }}</dd>
        <dt>待扣积分</dt><dd>{{ state.formatPoints(inspectedTask.status === 'settlement_pending' ? inspectedTask.due_points : null) }}</dd>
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
  <a-modal :open="!!refundTask" title="退还积分" ok-text="确认退还" cancel-text="取消" :confirm-loading="state.busy"
    :ok-button-props="{ disabled: !reasonLength || reasonLength > 256 || refundAmount === '0' }"
    :cancel-button-props="{ disabled: state.busy }" :mask-closable="false" @ok="confirmRefund" @cancel="closeRefund">
    <template v-if="refundTask">
      <p>将此任务尚未退还的 <strong>{{ refundAmount }}</strong> 积分退回用户 <strong>{{ refundTask.username }}</strong> 的钱包。已生成的结果不受影响。</p>
      <p class="muted">任务 ID：{{ refundTask.id }}</p>
      <a-form layout="vertical"><a-form-item label="退还原因（必填，最多 256 字）" html-for="generation-refund-reason">
        <a-textarea id="generation-refund-reason" v-model:value="refundReason" :rows="3" :disabled="state.busy" />
      </a-form-item></a-form>
      <a-alert v-if="state.alert" :message="state.alert" type="error" show-icon />
    </template>
  </a-modal>
</template>

<style scoped>
.trend-card { min-width: 0; margin-bottom: var(--pro-section-gap, 20px); }
.task-card { min-width: 0; }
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
