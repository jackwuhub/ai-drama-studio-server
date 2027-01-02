<script setup lang="ts">
import TableAction from '../../components/TableAction.vue'
import { computed, onMounted, onScopeDispose, ref, watch } from 'vue'
import RechargeSource from '../../components/RechargeSource.vue'
import BusinessDatePicker from '../../components/BusinessDatePicker.vue'
import type { AdminRecharge } from '../../api'
import type { PaymentOrder, PaymentOrderFilters, PaymentOrderStatus } from '../../api/payment-types.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { hasPayment, money, paymentStatuses, paymentStatusLabel } from '../payment/presentation.ts'
import WechatOrderDetails from './WechatOrderDetails.vue'

const props = defineProps<{ state: WorkspaceState }>()
const detail = ref<AdminRecharge | null>(null)
const sourceCode = ref('')
const sourceCodeError = ref('')
const sourceCodeLoading = ref(false)
async function revealSourceCode() {
  const record = detail.value
  if (!record?.external_reference || sourceCodeLoading.value) return
  sourceCodeLoading.value = true; sourceCodeError.value = ''
  try {
    const result = await props.state.api.pointCode(record.external_reference)
    if (detail.value?.id === record.id) sourceCode.value = result.code
  } catch (e) { if (detail.value?.id === record.id) sourceCodeError.value = props.state.explain(e) }
  finally { sourceCodeLoading.value = false }
}
function closeDetail() { detail.value = null; sourceCode.value = ''; sourceCodeError.value = '' }
const reverseRecord = ref<AdminRecharge | null>(null)
const source = ref<'manual' | 'wechat' | 'point_code' | ''>('')
const statusFilter = ref<PaymentOrderStatus | 'credited' | 'reversed' | ''>('')
const orderNumber = ref('')
const wechatOrderId = ref('')
const wechatOpenRefund = ref(false)
const wechatRows = ref<PaymentOrder[]>([])
const wechatCursor = ref('')
const wechatError = ref('')
const wechatLoading = ref(false)
const wechatIncluded = ref(false)
const summary = ref<{ points: string; paid_amount: string } | null>(null)
const summaryError = ref('')
const summaryLoading = ref(false)
let summaryRequest = 0
let summaryFilters: { username?: string; from?: string; to?: string; source?: string; status?: string; order_no?: string } = {}

let submittedFilters: PaymentOrderFilters = {}
let active = true
let reloadOnEnable = false
onScopeDispose(() => { active = false })

type RechargeRow =
  | { key: string; source: 'manual'; username: string; points: string; createdAt: string; status: 'credited' | 'reversed'; manual: AdminRecharge }
  | { key: string; source: 'wechat'; username: string; points: number; createdAt: string; status: PaymentOrderStatus; wechat: PaymentOrder }

const statuses: Record<RechargeRow['status'], { label: string; color: string }> = {
  ...paymentStatuses,
  credited: { label: '已发放', color: 'green' },
  reversed: { label: '已冲正', color: 'default' },
}

const rows = computed<RechargeRow[]>(() => {
  const manual = props.state.rechargeRows.map(record => ({
    key: `manual:${record.id}`, source: 'manual', username: record.username, points: record.points,
    createdAt: record.created_at, status: record.reversal ? 'reversed' : 'credited', manual: record,
  } satisfies RechargeRow))
  const { status, order_no } = props.state.rechargeSubmittedFilters
  const selectedManual = manual.filter(row => (!status || status === row.status) && (!order_no || row.manual.id.toLowerCase().includes(order_no.toLowerCase())))
  if (!props.state.paymentHistoryAvailable) return selectedManual
  const wechat = wechatRows.value.map((order): RechargeRow => ({
    key: `wechat:${order.id}`, source: 'wechat', username: order.username, points: order.points,
    createdAt: order.createdAt, status: order.status, wechat: order,
  }))
  return [...selectedManual, ...wechat].sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt) || a.key.localeCompare(b.key))
})

const showMore = computed(() => !!(props.state.rechargeCursor || wechatCursor.value))

async function applyFilters() {
  if (props.state.busy || wechatLoading.value) return
  const previous = props.state.rechargeSubmittedFilters
  const enabled = props.state.paymentHistoryAvailable
  const status = enabled ? statusFilter.value : ''
  const manualStatus = status === 'credited' || status === 'reversed' ? status : undefined
  const paymentStatus = status && !manualStatus ? status as PaymentOrderStatus : undefined
  const orderNo = enabled ? orderNumber.value.trim() : ''
  const selection = enabled ? source.value : props.state.rechargeFilters.source || ''
  if (enabled) props.state.rechargeFilters.source = selection === 'wechat' ? '' : selection
  await props.state.applyRechargeFilters({ skipManual: selection === 'wechat' || !!paymentStatus, orderNo: orderNo || undefined, manualStatus })
  if (!active || props.state.rechargeSubmittedFilters === previous) return
  const { username, from, to } = props.state.rechargeSubmittedFilters
  submittedFilters = { username, from, to, status: paymentStatus, order_no: orderNo }
  wechatIncluded.value = props.state.paymentHistoryAvailable && selection !== 'manual' && selection !== 'point_code' && !manualStatus
  wechatRows.value = []; wechatError.value = ''; wechatCursor.value = ''
  summaryFilters = { username, from, to, source: selection, status: enabled ? status : '', order_no: orderNo }
  await Promise.all([loadSummary(), wechatIncluded.value ? loadWechat(false) : Promise.resolve()])
}

async function loadSummary() {
  const request = ++summaryRequest
  summary.value = null; summaryError.value = ''; summaryLoading.value = true
  try {
    const result = await props.state.api.adminRechargeSummary(summaryFilters)
    if (active && request === summaryRequest) summary.value = result
  } catch (error) {
    if (active && request === summaryRequest) summaryError.value = props.state.explain(error)
  } finally {
    if (active && request === summaryRequest) summaryLoading.value = false
  }
}

async function submitReverse() {
  await props.state.reverse()
  if (active && !props.state.reverseId) await loadSummary()
}

async function loadWechat(more: boolean) {
  if (!wechatIncluded.value || wechatLoading.value) return
  wechatLoading.value = true; wechatError.value = ''
  try {
    const api = await props.state.paymentApi()
    const page = await api.adminPaymentOrders(submittedFilters, more ? wechatCursor.value : '')
    if (!active) return
    const existing = new Set(wechatRows.value.map(item => item.id))
    wechatRows.value = more ? [...wechatRows.value, ...page.items.filter(item => !existing.has(item.id))] : page.items
    wechatCursor.value = page.next_cursor ?? ''
  } catch (error) { if (active) wechatError.value = props.state.explain(error) }
  finally { wechatLoading.value = false }
}
async function moreRows() {
  await Promise.all([props.state.rechargeCursor && props.state.nextRecharges(), wechatCursor.value && loadWechat(true)])
}
function updateWechat(order: PaymentOrder) {
  wechatRows.value = wechatRows.value.flatMap(item => item.id !== order.id ? [item]
    : submittedFilters.status && submittedFilters.status !== order.status ? [] : [order])
  void loadSummary()
}
onMounted(() => { void applyFilters() })
watch(() => [props.state.paymentHistoryAvailable, props.state.busy, wechatLoading.value] as const, ([enabled, busy, loading], [oldEnabled]) => {
  if (enabled !== oldEnabled) reloadOnEnable = true
  if (active && reloadOnEnable && !busy && !loading) { reloadOnEnable = false; void applyFilters() }
})

function sourceLabel(source: string) {
  return source === 'point_code_recharge' ? '充值码兑换' : source === 'manual_recharge' || source === 'manual' ? '人工充值' : source
}
function showDetail(row: RechargeRow) {
  if (row.source === 'manual') { sourceCode.value = ''; sourceCodeError.value = ''; detail.value = row.manual }
  else { wechatOpenRefund.value = false; wechatOrderId.value = row.wechat.id }
}
function openWechatRefund(order: PaymentOrder) {
  if (!order.canRefund || order.refundableFen <= 0) return
  wechatOpenRefund.value = true
  wechatOrderId.value = order.id
}
function openReverse(record: AdminRecharge) {
  detail.value = null
  reverseRecord.value = record
  props.state.reverseReason = ''
  props.state.rechargeResult = ''
  props.state.reverseId = record.id
}
function closeReverse() {
  if (props.state.busy) return
  props.state.reverseId = ''
  props.state.reverseReason = ''
  props.state.rechargeResult = ''
  reverseRecord.value = null
}
</script>
<template>
  <a-card title="充值记录">
    <template v-if="state.paymentEnabled" #extra><a-button type="primary" @click="state.chooseTab('积分套餐')">管理积分套餐</a-button></template>
    <a-alert v-if="wechatError" class="wallet-note" message="微信支付订单加载失败" :description="wechatError" type="error" show-icon />
    <a-form layout="vertical" class="filter-form" @submit.prevent="applyFilters">
      <a-row :gutter="12" align="bottom">
        <a-col :xs="24" :sm="12" :xl="6"><a-form-item label="用户名"><a-input v-model:value="state.rechargeFilters.username" /></a-form-item></a-col>
        <a-col v-if="state.paymentHistoryAvailable" :xs="24" :sm="12" :xl="6"><a-form-item label="订单号"><a-input v-model:value="orderNumber" allow-clear :maxlength="64" placeholder="订单号 / 商户单号 / 微信交易号" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="6"><a-form-item label="开始时间"><BusinessDatePicker v-model:value="state.rechargeFilters.from" show-time format="YYYY-MM-DD HH:mm" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="6"><a-form-item label="结束时间"><BusinessDatePicker v-model:value="state.rechargeFilters.to" show-time format="YYYY-MM-DD HH:mm" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="3">
          <a-form-item label="来源">
            <a-select :dropdown-match-select-width="false" v-if="state.paymentHistoryAvailable" v-model:value="source" @change="statusFilter = ''">
              <a-select-option value="">全部</a-select-option>
              <a-select-option value="manual">人工充值</a-select-option>
              <a-select-option value="wechat">微信支付</a-select-option>
              <a-select-option value="point_code">充值码兑换</a-select-option>
            </a-select>
            <a-select :dropdown-match-select-width="false" v-else v-model:value="state.rechargeFilters.source">
              <a-select-option value="">全部</a-select-option>
              <a-select-option value="manual">人工充值</a-select-option>
              <a-select-option value="point_code">充值码兑换</a-select-option>
            </a-select>
          </a-form-item>
        </a-col>
        <a-col v-if="state.paymentHistoryAvailable" :xs="24" :sm="12" :xl="5">
          <a-form-item label="状态">
            <a-select :dropdown-match-select-width="false" v-model:value="statusFilter">
              <a-select-option value="">全部</a-select-option>
              <a-select-option v-for="(entry, value) in statuses" :key="value" :value="value" :disabled="source === 'wechat' && ['credited', 'reversed'].includes(value) || (source === 'manual' || source === 'point_code') && !['credited', 'reversed'].includes(value)">{{ entry.label }}</a-select-option>
            </a-select>
          </a-form-item>
        </a-col>
        <a-col :xs="24" :sm="12" :xl="3"><a-form-item><a-button type="primary" html-type="submit" :loading="state.busy || wechatLoading">查询</a-button></a-form-item></a-col>
      </a-row>
    </a-form>
    <div class="recharge-summary" aria-label="充值汇总" aria-live="polite">
      <p v-if="summaryLoading">正在统计充值数据…</p>
      <p v-else-if="summaryError">充值汇总暂不可用</p>
      <template v-else-if="summary">
        <a-statistic title="充值积分" :value="state.formatPoints(summary.points)" :value-style="{ fontSize: '16px' }" />
        <a-statistic title="支付金额" :value="`¥${summary.paid_amount}`" :value-style="{ fontSize: '16px' }" />
      </template>
    </div>
    <a-table :loading="state.busy || wechatLoading" :data-source="rows" :pagination="false" row-key="key" :scroll="rows.length ? { x: state.paymentHistoryAvailable ? 952 : 858 } : undefined" table-layout="fixed">
      <template #emptyText>{{ state.busy || wechatLoading ? '正在读取…' : wechatError ? '充值记录暂不可用' : showMore ? '已加载记录中暂无匹配项' : '暂无匹配记录' }}</template>
      <a-table-column key="created_at" title="时间" :width="166"><template #default="{ record }">{{ state.formatTime(record.createdAt) }}</template></a-table-column>
      <a-table-column key="username" data-index="username" title="用户" :width="104"  ellipsis />
      <a-table-column key="source" title="来源" :width="112"><template #default="{ record }"><RechargeSource :source="record.source === 'manual' && record.manual.source === 'point_code_recharge' ? 'point_code' : record.source" /></template></a-table-column>
      <a-table-column key="points" title="积分" :width="96"><template #default="{ record }">{{ state.formatPoints(record.points) }}</template></a-table-column>
      <a-table-column v-if="state.paymentHistoryAvailable" key="payment" title="实付金额" :width="96">
        <template #default="{ record }">{{ record.wechat && hasPayment(record.wechat) ? money(record.wechat.priceFen) : '—' }}</template>
      </a-table-column>
      <a-table-column key="description" :title="state.paymentHistoryAvailable ? '充值说明' : '原因'" ellipsis><template #default="{ record }">{{ record.wechat ? record.wechat.packageName : record.manual.reason || '—' }}</template></a-table-column>
      <a-table-column key="status" title="状态" :width="84">
        <template #default="{ record }: { record: RechargeRow }">
          <a-tag :color="(statuses[record.status] ?? paymentStatusLabel(record.status as PaymentOrderStatus)).color">{{ (statuses[record.status] ?? paymentStatusLabel(record.status as PaymentOrderStatus)).label }}</a-tag>
          <div v-if="record.source === 'wechat' && record.wechat.refundedFen > 0" class="muted">累计已退 {{ money(record.wechat.refundedFen) }}</div>
          <div v-if="record.source === 'manual' && record.manual.reversal" class="muted">
            扣回 {{ state.formatPoints(record.manual.reversal.recovered_points) }}，未追回 {{ state.formatPoints(record.manual.reversal.unrecovered_points) }}
          </div>
        </template>
      </a-table-column>
       <a-table-column key="actions" title="操作" fixed="right" :width="136">
        <template #default="{ record }">
           <a-space :size="6">
              <TableAction label="查看充值记录详情" text="详情" tone="view" @click="showDetail(record)" />
             <TableAction v-if="record.wechat && record.wechat.refundableFen > 0" label="退款" tone="danger" :disabled="!state.paymentEnabled || !record.wechat.canRefund" @click="openWechatRefund(record.wechat)" />
              <TableAction v-if="record.manual?.source === 'manual_recharge' && !record.manual.reversal" label="冲正此笔充值" text="冲正" tone="danger" @click="openReverse(record.manual)" />
          </a-space>
        </template>
      </a-table-column>
    </a-table>
    <a-button v-if="showMore" class="more" :loading="state.busy || wechatLoading" @click="moreRows">加载更多</a-button>
  </a-card>
  <DialogHost :open="!!(state.paymentHistoryAvailable && !!wechatOrderId)">
    <WechatOrderDetails v-if="state.paymentHistoryAvailable && wechatOrderId" :key="wechatOrderId" :order-id="wechatOrderId" :state="state" :open-refund="wechatOpenRefund" @update="updateWechat" @close="wechatOrderId = ''" />
    </DialogHost>
  <a-modal :open="!!detail" title="充值记录详情" @cancel="closeDetail">
    <a-descriptions v-if="detail" :column="1" bordered size="small">
      <a-descriptions-item label="记录 ID">{{ detail.id }}</a-descriptions-item>
      <a-descriptions-item label="用户">{{ detail.username }}</a-descriptions-item>
      <a-descriptions-item label="积分">{{ state.formatPoints(detail.points) }}</a-descriptions-item>
      <a-descriptions-item label="来源">{{ sourceLabel(detail.source) }}</a-descriptions-item>
      <a-descriptions-item label="原因">{{ detail.reason || '—' }}</a-descriptions-item>
      <a-descriptions-item v-if="detail.external_reference"  :label="detail.source === 'point_code_recharge' ? '兑换码编号' : '外部引用'">{{ detail.external_reference }}</a-descriptions-item>
      <a-descriptions-item v-if="detail.source === 'point_code_recharge' && detail.external_reference" label="来源兑换码">
        <span v-if="sourceCode">{{ sourceCode }}</span>
        <a-button v-else type="link" :loading="sourceCodeLoading" @click="revealSourceCode">查看兑换码</a-button>
        <div v-if="sourceCodeError" class="muted">{{ sourceCodeError }}</div>
      </a-descriptions-item>
      <a-descriptions-item label="创建时间">{{ state.formatTime(detail.created_at) }}</a-descriptions-item>
      <a-descriptions-item label="冲正状态">{{ detail.reversal ? '已冲正' : '未冲正' }}</a-descriptions-item>
      <template v-if="detail.reversal">
        <a-descriptions-item label="实际扣回">{{ state.formatPoints(detail.reversal.recovered_points) }}</a-descriptions-item>
        <a-descriptions-item label="未追回">{{ state.formatPoints(detail.reversal.unrecovered_points) }}</a-descriptions-item>
        <a-descriptions-item label="冲正时间">{{ state.formatTime(detail.reversal.created_at) }}</a-descriptions-item>
      </template>
      <a-descriptions-item v-if="'reversal_reason' in detail && detail.reversal_reason" label="冲正原因">{{ detail.reversal_reason }}</a-descriptions-item>
    </a-descriptions>
    <template #footer>
      <a-button v-if="detail && !detail.reversal && detail.source === 'manual_recharge'" type="primary" danger @click="openReverse(detail)">冲正此笔</a-button>
    </template>
  </a-modal>
  <a-modal :open="!!state.reverseId" title="冲正充值记录" :mask-closable="!state.busy" :closable="!state.busy" @cancel="closeReverse">
    <a-descriptions v-if="reverseRecord" :column="1" bordered size="small" class="wallet-note">
      <a-descriptions-item label="记录 ID">{{ reverseRecord.id }}</a-descriptions-item>
      <a-descriptions-item label="用户">{{ reverseRecord.username }}</a-descriptions-item>
      <a-descriptions-item label="充值积分">{{ state.formatPoints(reverseRecord.points) }}</a-descriptions-item>
      <a-descriptions-item label="充值原因">{{ reverseRecord.reason || '—' }}</a-descriptions-item>
      <a-descriptions-item label="时间">{{ state.formatTime(reverseRecord.created_at) }}</a-descriptions-item>
    </a-descriptions>
    <a-alert message="冲正将扣回该用户积分；保留原充值记录，最多扣回当前可用积分，未追回部分不再追扣。请核对记录及原因。" type="warning" show-icon class="wallet-note" />
    <a-form id="recharge-reverse" layout="vertical" @submit.prevent="submitReverse"><a-form-item label="冲正原因" required><a-input v-model:value="state.reverseReason" maxlength="500" /></a-form-item></a-form>
      <template #footer><a-button type="primary" danger html-type="submit" form="recharge-reverse" :disabled="!state.reverseReason.trim()" :loading="state.busy">确认冲正</a-button></template>
  </a-modal>
</template>

<style scoped>
.recharge-summary {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 20px;
  align-items: center;
  margin: 0 0 10px;
  padding: 6px 12px;
  border: 1px solid var(--pro-accent-line);
  border-radius: var(--material-inset-radius);
  background: var(--pro-tint);
  color: var(--pro-text);
  font-variant-numeric: tabular-nums;
}
.recharge-summary p { margin: 0; }
.recharge-summary :deep(.ant-statistic) { display: flex; align-items: baseline; gap: 6px; }
.recharge-summary :deep(.ant-statistic-title) { margin: 0; color: var(--pro-text); }
.recharge-summary :deep(.ant-statistic-content) { color: var(--pro-primary); line-height: 1.35; }
</style>
