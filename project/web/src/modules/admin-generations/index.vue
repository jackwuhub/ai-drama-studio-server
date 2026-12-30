<script setup lang="ts">
import TableAction from '../../components/TableAction.vue'
import { computed, onBeforeUnmount, ref } from 'vue'
import { formatActualCharge, refundablePoints } from '../../api/client'
import type { AdminGeneration, AdminGenerationFilters, AdminMediaDetail } from '../../api/types'
import ModelIcon from '../../components/ModelIcon.vue'
import BusinessDatePicker from '../../components/BusinessDatePicker.vue'
import CredentialValue from '../../components/CredentialValue.vue'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
import GenerationParameters from '../generations/GenerationParameters.vue'
import { generationStatusLabel, taskDeliveryProgressLabel, taskSettlementReason, upstreamQueueNote, showPendingCharge } from '../generations/status'
import { adminBillingLabel, adminBillingOptions, hasUpstreamRefund, operatorBillingRows, operatorSettlementReason } from './billing-details'
const props = defineProps<{ state: WorkspaceState }>()
async function submitFilters() {
  if (props.state.busy) return
  await props.state.applyAdminGenerationFilters(props.state.adminGenerationFilters.status ?? '')
}
const settlementFilter = computed({
  get: () => props.state.adminGenerationFilters.settlement_status ?? '',
  set: (value: AdminGenerationFilters['settlement_status']) => { props.state.adminGenerationFilters.settlement_status = value },
})
const visibleSettlementOptions = computed(() => settlementFilter.value && !adminBillingOptions.some(option => option.value === settlementFilter.value)
  ? [...adminBillingOptions, { value: settlementFilter.value, label: '原账务筛选（下钻）', disabled: true }]
  : adminBillingOptions)

const types: Record<string, string> = { text: '文本', image: '图片', video: '视频' }
const taskStatuses = ['submitting', 'running', 'submit_unknown', 'succeeded', 'failed']
const typeOptions = [{ value: '', label: '全部类型' }, ...Object.entries(types).map(([value, label]) => ({ value, label }))]
const statusOptions = computed(() => {
  return [{ value: '', label: '全部任务状态' }, ...taskStatuses.map(value => ({ value, label: generationStatusLabel(value) }))]
})
const reviewReasonLabels: Readonly<Record<string, string>> = {
  charged_undelivered: '已扣费，未交付', submission_unconfirmed: '未确认上游是否受理', result_unverified: '尚未核实生成结果',
  billing_mismatch: '账单金额不一致', billing_overdue: '账务等待超时',
}
function reviewReason(task: AdminGeneration) {
  const reason = task.review_reason
  return reason ? (Object.hasOwn(reviewReasonLabels, reason) ? reviewReasonLabels[reason] : '待人工复核') : ''
}
const terminalReasonLabels: Record<string, string> = {
  operator_closed: '运营结束', submit_timeout_unconfirmed: '提交超时，未能确认上游是否受理', legacy_expired: '历史任务已结束，未记录具体原因',
  media_submit_timeout_no_charge: '提交未确认超时，未扣费', media_delivery_timeout_no_charge: '交付超时，未扣费',
  media_delivery_timeout_cost_absorbed: '交付超时，已释放预占；上游费用由平台承担',
  delivery_deadline_exceeded: '交付超时',
  upstream_failed: '上游确认任务失败，但未记录具体原因', upstream_rejected: '上游拒绝执行任务', upstream_cancelled: '上游取消了任务',
  content_policy_violation: '内容不符合上游服务的安全政策', content_filter: '内容被上游安全过滤拦截',
  invalid_request_error: '上游判定请求无效', invalid_parameter: '上游判定生成参数无效', model_not_found: '上游找不到所选模型',
  insufficient_quota: '上游服务额度不足', rate_limit_exceeded: '请求超过上游服务的频率限制', server_error: '上游服务发生内部错误',
}
function failureReason(task: Pick<AdminGeneration, 'status' | 'status_reason'>) {
  if (task.status !== 'failed' && task.status !== 'expired') return ''
  const code = task.status_reason
  return (code && Object.hasOwn(terminalReasonLabels, code) ? terminalReasonLabels[code] : '未记录具体失败原因')
}
// The wire field name is historical; this project's AiCost amounts are RMB.
function upstreamNetCost(task: AdminGeneration) { return props.state.formatPoints(task.upstream_net_usd) }
const refundTask = ref<AdminGeneration | null>(null)
const inspectedTask = ref<AdminGeneration | null>(null)
const mediaDetail = ref<AdminMediaDetail | null>(null)
const mediaDetailState = ref<'idle' | 'loading' | 'ready' | 'error'>('idle')
const liveTask = computed(() => {
  const task = inspectedTask.value
  const detail = mediaDetail.value
  if (!task || !detail) return task
  return { ...task, status: detail.status ?? task.status, delivery_status: detail.delivery_status ?? task.delivery_status,
    billing_stage: detail.billing_stage ?? task.billing_stage, settlement_status: detail.settlement_status ?? task.settlement_status,
    result_state: detail.result_state ?? task.result_state, result_expires_at: detail.result_expires_at ?? task.result_expires_at,
    delivered_at: detail.delivered_at ?? task.delivered_at,
    status_reason: detail.status ? detail.status_reason : task.status_reason, review_reason: detail.status ? detail.review_reason : task.review_reason }
})
const activeDetail = computed(() => ['reserved', 'submitting', 'queued', 'running'].includes(liveTask.value?.status ?? ''))
const inspectedFailureReason = computed(() => liveTask.value ? failureReason(liveTask.value) : '')
const billingRows = computed(() => inspectedTask.value ? operatorBillingRows(inspectedTask.value.type, mediaDetail.value?.billing_details) : [])
const inspectedSettlementReason = computed(() => liveTask.value
  ? operatorSettlementReason(mediaDetail.value?.settlement_reason) ?? taskSettlementReason(liveTask.value.settlement_status) : '')
let detailRequest: AbortController | null = null
let detailTimer: ReturnType<typeof setTimeout> | undefined
function closeSummary() {
  clearTimeout(detailTimer)
  detailRequest?.abort()
  detailRequest = null
  inspectedTask.value = null
  mediaDetail.value = null
  mediaDetailState.value = 'idle'
}
async function inspectTask(task: AdminGeneration) {
  closeSummary()
  inspectedTask.value = task
  await refreshTaskDetail()
}
async function refreshTaskDetail() {
  const task = inspectedTask.value
  if (!task || detailRequest) return
  clearTimeout(detailTimer)
  const request = new AbortController()
  detailRequest = request
  if (!mediaDetail.value) mediaDetailState.value = 'loading'
  try {
    const detail = await props.state.api.adminMediaDetail(task.id, request.signal)
    if (detailRequest === request) {
      mediaDetail.value = detail
      mediaDetailState.value = 'ready'
    }
  } catch {
    if (detailRequest === request) mediaDetailState.value = 'error'
  } finally {
    if (detailRequest === request) {
      detailRequest = null
      if (activeDetail.value) detailTimer = setTimeout(() => { void refreshTaskDetail() }, 2000)
    }
  }
}
onBeforeUnmount(closeSummary)
const manualTask = ref<{ id: string; requestID: string } | null>(null)
const manualConsume = ref('')
const manualRefund = ref('0')
const manualReason = ref('')
const manualSaving = ref(false)
const manualError = ref('')
const usAmount = /^[0-9]{1,14}(\.[0-9]{1,12})?$/
const manualValid = computed(() => usAmount.test(manualConsume.value.trim()) && usAmount.test(manualRefund.value.trim()) && !!manualReason.value.trim())
const canManuallySettle = computed(() => !!liveTask.value && mediaDetail.value?.can_manually_settle === true)
const canClose = computed(() => !!liveTask.value && mediaDetail.value?.can_close === true)
function openManualSettlement() {
  if (!inspectedTask.value || !canManuallySettle.value || !mediaDetail.value?.upstream_request_id || props.state.busy) return
  manualTask.value = { id: inspectedTask.value.id, requestID: mediaDetail.value.upstream_request_id }
  manualConsume.value = ''
  manualRefund.value = '0'
  manualReason.value = manualError.value = ''
}
async function confirmManualSettlement() {
  const target = manualTask.value
  if (!target || !manualValid.value || manualSaving.value) return
  manualSaving.value = true
  manualError.value = ''
  try {
    await props.state.api.manuallySettleGeneration(target.id, { request_id: target.requestID, consume_usd: manualConsume.value.trim(), refund_usd: manualRefund.value.trim(), reason: manualReason.value.trim() })
    manualTask.value = null
    closeSummary()
    await props.state.refreshAdminGenerations()
    props.state.success = '已补录账务证据，请核对交付与结算状态。'
  } catch (error) {
    manualError.value = props.state.explain(error)
  } finally { manualSaving.value = false }
}
const refundReason = ref('')
const reasonLength = computed(() => [...refundReason.value.trim()].length)
const refundAmount = computed(() => refundTask.value ? refundablePoints(refundTask.value.actual_charged_points, refundTask.value.refunded_points) : '0')
function openRefund(task: AdminGeneration) {
  props.state.alert = ''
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
function openClose() {
  if (!inspectedTask.value || !canClose.value || props.state.busy) return
  props.state.alert = ''
  closeReason.value = ''
  taskToClose.value = inspectedTask.value
}
function dismissClose() {
  if (props.state.busy) return
  taskToClose.value = null
  closeReason.value = ''
}
async function confirmClose() {
  if (!taskToClose.value || taskToClose.value.id !== inspectedTask.value?.id || !canClose.value || !closeReasonValid.value || props.state.busy) return
  if (await props.state.closeAdminGeneration(taskToClose.value.id, closeReason.value.trim())) {
    dismissClose()
    closeSummary()
  }
}
</script>
<template>
   <a-card title="生成任务运营列表" class="task-card">
  <p class="muted task-note" data-workspace-reveal="content">交付与结算独立统计。详情可查看任务编号、计费依据、已记录的用量及媒体参数，不提供结果下载。</p>
   <a-form layout="vertical" class="filter-form" @submit.prevent="submitFilters">
    <a-row :gutter="12" align="bottom">
      <a-col :xs="24" :sm="12" :xl="6"><a-form-item label="任务 ID"><a-input v-model:value="state.adminGenerationFilters.task_id" aria-label="任务 ID" placeholder="精确匹配" allow-clear maxlength="36" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="3"><a-form-item label="用户名"><a-input v-model:value="state.adminGenerationFilters.username" placeholder="精确匹配" maxlength="32" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item v-if="state.adminGenerationFilters.offering_id !== undefined" label="配置 UUID"><a-input v-model:value="state.adminGenerationFilters.offering_id" placeholder="精确匹配" allow-clear maxlength="36" /></a-form-item><a-form-item v-else label="模型 ID"><a-input v-model:value="state.adminGenerationFilters.model_id" placeholder="精确匹配" allow-clear maxlength="160" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="3"><a-form-item label="类型"><a-select :dropdown-match-select-width="false" v-model:value="state.adminGenerationFilters.type" :options="typeOptions" /></a-form-item></a-col>
         <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="任务状态"><a-select :dropdown-match-select-width="false" v-model:value="state.adminGenerationFilters.status" aria-label="任务状态" :options="statusOptions" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="账务状态"><a-select :dropdown-match-select-width="false" v-model:value="settlementFilter" :options="visibleSettlementOptions" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="开始时间（含）"><BusinessDatePicker v-model:value="state.adminGenerationFilters.from" show-time format="YYYY-MM-DD HH:mm:ss" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="结束时间（不含）"><BusinessDatePicker v-model:value="state.adminGenerationFilters.to" show-time format="YYYY-MM-DD HH:mm:ss" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="3"><a-form-item><a-button type="primary" html-type="submit" :loading="state.busy">查询</a-button></a-form-item></a-col>
    </a-row>
  </a-form>
    <a-table class="task-table" table-layout="fixed" :data-source="state.adminGenerations" :loading="state.busy" :pagination="false" row-key="id" :scroll="state.adminGenerations.length ? { x: 1048 } : undefined">
    <template #emptyText>暂无匹配任务</template>
    <a-table-column key="created_at" title="创建时间" :width="166"><template #default="{ record }"><span class="cell-ellipsis number" :title="state.formatTime(record.created_at)">{{ state.formatTime(record.created_at) }}</span></template></a-table-column>
    <a-table-column key="username" title="用户" :width="112"><template #default="{ record }"><span class="cell-ellipsis" :title="record.username">{{ record.username || '—' }}</span></template></a-table-column>
    <a-table-column key="model" title="模型">
      <template #default="{ record }">
        <span v-if="record.model || record.model_id" class="model-identity">
          <ModelIcon :model-id="record.model || record.model_id" :upstream="record.icon" />
          <span class="cell-ellipsis" :title="record.model || record.model_id">{{ record.model || record.model_id }}</span>
        </span>
        <span v-else>—</span>
      </template>
    </a-table-column>
    <a-table-column key="type" title="类型" :width="64"><template #default="{ record }">{{ types[record.type] ?? record.type }}</template></a-table-column>
    <a-table-column key="status" title="交付" :width="80"><template #default="{ record }">
      <a-tooltip :title="taskDeliveryProgressLabel(record)" :trigger="['hover', 'focus']">
        <a-tag class="delivery-tag" tabindex="0">{{ taskDeliveryProgressLabel(record) }}</a-tag>
      </a-tooltip>
      <a-tooltip v-if="failureReason(record)" :trigger="['hover', 'focus']" placement="topLeft" :overlay-style="{ maxWidth: 'min(360px, calc(100vw - 32px))' }">
        <template #title><div class="failure-tooltip">{{ failureReason(record) }}</div></template>
        <span class="cell-ellipsis failure-reason" tabindex="0">{{ failureReason(record) }}</span>
      </a-tooltip>
      <div v-if="reviewReason(record)" class="muted cell-ellipsis" :title="reviewReason(record)">{{ reviewReason(record) }}</div>
    </template></a-table-column>
    <a-table-column key="settlement_status" title="账务" :width="72"><template #default="{ record }">{{ adminBillingLabel(record) }}</template></a-table-column>
    <a-table-column key="actual_charged_points" title="实扣积分" align="right" :width="96"><template #default="{ record }"><span class="cell-ellipsis number" :title="formatActualCharge(record)">{{ formatActualCharge(record) }}</span></template></a-table-column>
    <a-table-column key="upstream_net_cost" title="上游净成本（元）" align="right" :width="112"><template #default="{ record }"><span class="cell-ellipsis number" :title="upstreamNetCost(record)">{{ upstreamNetCost(record) }}</span></template></a-table-column>
     <a-table-column key="actions" title="操作" fixed="right" :width="136"><template #default="{ record }">
       <a-space>
         <TableAction label="查看任务详情" text="详情" tone="view" @click="inspectTask(record)" />
          <TableAction v-if="record.refundable" label="退还积分" text="退还" tone="danger" :disabled="state.busy" @click="openRefund(record)" />
       </a-space>
    </template></a-table-column>
   </a-table>
  <a-button v-if="state.adminGenerationCursor" class="more" :disabled="state.busy" @click="state.nextAdminGenerations">加载更多</a-button>
  </a-card>
  <a-drawer title="任务详情" :open="!!inspectedTask" width="min(100vw, 520px)" @close="closeSummary">
     <template v-if="inspectedTask && liveTask">
      <dl class="task-summary">
        <dt>任务 ID</dt><dd><code>{{ inspectedTask.id }}</code></dd>
        <dt>用户</dt><dd>{{ inspectedTask.username }}</dd>
        <dt>模型</dt>
        <dd>
          <span v-if="inspectedTask.model || inspectedTask.model_id" class="model-identity">
            <ModelIcon :model-id="inspectedTask.model || inspectedTask.model_id || ''" :upstream="inspectedTask.icon" />
            <span>
              {{ inspectedTask.model || inspectedTask.model_id }}
              <code v-if="inspectedTask.model && inspectedTask.model_id && inspectedTask.model_id !== inspectedTask.model" class="summary-model-id">{{ inspectedTask.model_id }}</code>
            </span>
          </span>
          <span v-else>—</span>
        </dd>
         <dt>任务状态</dt><dd>{{ taskDeliveryProgressLabel(liveTask) }}<div v-if="upstreamQueueNote(liveTask)" class="muted">{{ upstreamQueueNote(liveTask) }}</div></dd>
        <template v-if="reviewReason(liveTask)"><dt>复核原因</dt><dd>{{ reviewReason(liveTask) }}</dd></template>
        <template v-if="inspectedFailureReason">
          <dt>失败原因</dt><dd>{{ inspectedFailureReason }}</dd>
        </template>
           <dt>账务状态</dt><dd>{{ adminBillingLabel(liveTask) }}<div v-if="inspectedSettlementReason" class="muted">{{ inspectedSettlementReason }}</div></dd>
           <dt>上游 Request ID</dt>
           <dd>
             <CredentialValue v-if="mediaDetail?.upstream_request_id" :value="mediaDetail.upstream_request_id" label="上游 Request ID" />
             <span v-else-if="mediaDetailState === 'loading'">读取中…</span>
             <a-button v-else-if="mediaDetailState === 'error'" type="link" @click="refreshTaskDetail">读取失败，重试</a-button>
             <span v-else-if="activeDetail" class="muted">暂未记录，自动刷新中</span>
             <span v-else class="muted">未记录上游请求 ID</span>
           </dd>
        <template v-if="liveTask.status_reason === 'response_incomplete'">
          <dt>状态原因</dt><dd>响应不完整：已有上游请求号，但未保存完整响应；不代表未扣费，请勿直接重试。</dd>
        </template>
        <dt>创建时间</dt><dd>{{ state.formatTime(inspectedTask.created_at) }}</dd>
        <dt>已退积分</dt><dd>{{ state.formatPoints(inspectedTask.refunded_points) }}</dd>
        <dt>实扣积分</dt><dd>{{ formatActualCharge(inspectedTask) }}</dd>
        <dt>预占积分</dt><dd>{{ state.formatPoints(inspectedTask.reserved_points) }}</dd>
        <template v-if="showPendingCharge(inspectedTask)"><dt>待扣积分</dt><dd>{{ state.formatPoints(inspectedTask.due_points) }}</dd></template>
        <dt>上游净成本（元）</dt><dd>{{ upstreamNetCost(inspectedTask) }}</dd>
        <template v-if="hasUpstreamRefund(inspectedTask.upstream_refund_raw)">
          <dt>上游原始消耗（元）</dt><dd>{{ state.formatPoints(inspectedTask.upstream_consume_raw) }}</dd>
          <dt>上游原始退款（元）</dt><dd>{{ state.formatPoints(inspectedTask.upstream_refund_raw) }}</dd>
        </template>
      </dl>
       <section class="summary-billing" aria-label="计费明细">
         <a-descriptions v-if="mediaDetail" title="计费明细" bordered :column="1">
           <a-descriptions-item v-for="row in billingRows" :key="row.label" :label="row.label"><span class="billing-value">{{ row.value }}</span></a-descriptions-item>
           <a-descriptions-item v-if="!billingRows.length" label="计费依据"><span class="muted">未记录</span></a-descriptions-item>
         </a-descriptions>
         <p v-if="mediaDetailState === 'loading'" class="muted" role="status">正在读取计费明细…</p>
         <div v-if="mediaDetailState === 'error'" class="billing-read-error">
           <span class="muted" role="status">暂时无法读取最新计费明细。</span>
           <a-button type="link" @click="refreshTaskDetail">重试</a-button>
         </div>
         <GenerationParameters v-if="mediaDetail && inspectedTask.type !== 'text'" :type="inspectedTask.type" :details="mediaDetail.details" />
       </section>
    </template>
    <template v-if="inspectedTask && (canManuallySettle || canClose)" #footer>
      <a-space wrap>
        <a-button v-if="canManuallySettle" type="primary" :disabled="state.busy || !mediaDetail?.upstream_request_id" @click="openManualSettlement">补录账单</a-button>
        <a-button v-if="canClose" danger :disabled="state.busy" @click="openClose">结束任务</a-button>
      </a-space>
    </template>
  </a-drawer>
  <a-modal :open="!!manualTask" title="补录账单" ok-text="确认补录" cancel-text="取消" :confirm-loading="manualSaving"
    :ok-button-props="{ danger: true, disabled: !manualValid }" :cancel-button-props="{ disabled: manualSaving }"
    :mask-closable="false" :closable="!manualSaving" :keyboard="!manualSaving" @ok="confirmManualSettlement" @cancel="!manualSaving && (manualTask = null)">
    <template v-if="manualTask">
       <p>请先在上游后台核对同一请求的原始账单，再填写金额（元）。补录可能扣除用户积分，不会将未交付的结果标记为已交付，也不会恢复内容。</p>
      <p class="muted">上游 Request ID：<code>{{ manualTask.requestID }}</code></p>
      <a-form layout="vertical">
         <a-form-item label="上游消耗（元）"><a-input v-model:value="manualConsume" inputmode="decimal" :disabled="manualSaving" /></a-form-item>
         <a-form-item label="上游退款（元）"><a-input v-model:value="manualRefund" inputmode="decimal" :disabled="manualSaving" /></a-form-item>
        <a-form-item label="核对说明"><a-textarea v-model:value="manualReason" :maxlength="256" :rows="2" :disabled="manualSaving" /></a-form-item>
      </a-form>
      <a-alert v-if="manualError" class="manual-error" type="error" show-icon :message="manualError" />
    </template>
  </a-modal>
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
     :ok-button-props="{ danger: true, disabled: !reasonLength || reasonLength > 256 || refundAmount === '0' }"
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
.task-note { margin: 0 0 16px; }
.task-table :deep(.ant-table-thead > tr > th), .task-table :deep(.ant-table-tbody > tr > td) { white-space: nowrap; vertical-align: middle; }
.model-identity { display: flex; align-items: center; gap: 8px; min-width: 0; }
.cell-ellipsis { display: block; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.failure-reason { margin-top: 2px; color: var(--pro-muted); font-size: 12px; cursor: help; }
.delivery-tag { display: inline-block; max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; margin-right: 0; vertical-align: middle; }
.failure-tooltip { white-space: normal; overflow-wrap: anywhere; }
.number { font-variant-numeric: tabular-nums; }
.task-summary { display: grid; grid-template-columns: minmax(105px, 1fr) minmax(0, 2fr); margin: 0 0 20px; }
.task-summary dt, .task-summary dd { margin: 0; padding-block: 8px; border-bottom: 1px solid var(--pro-line); }
.task-summary dd { overflow-wrap: anywhere; }
.summary-model-id { display: block; }
.summary-billing { display: grid; gap: 14px; min-width: 0; margin-bottom: 20px; }
.billing-value { overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
.billing-read-error { display: grid; justify-items: start; gap: 14px; }
.manual-error { margin-block-start: 14px; }
</style>
