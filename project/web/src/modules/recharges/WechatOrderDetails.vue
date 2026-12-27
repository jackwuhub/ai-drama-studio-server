<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref } from 'vue'
import { ApiError } from '../../api'
import type { PaymentOrder } from '../../api/payment-types.ts'
import { formatBusinessTime } from '../../shared/business-time.ts'
import { formatPoints } from '../../shared/points.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { hasPayment, money, parseHundredths, paymentStatusLabel, refundStatuses } from '../payment/presentation.ts'

const props = defineProps<{ orderId: string; state: WorkspaceState; openRefund?: boolean }>()
const emit = defineEmits<{ close: []; update: [order: PaymentOrder] }>()
const order = ref<PaymentOrder>()
const action = ref<'query' | 'refund' | null>(null)
const feedback = ref<{ type: 'success' | 'error' | 'warning'; text: string } | null>(null)
const refundAmount = ref('')
const refundError = ref('')
const loading = ref(false)
const busy = ref(false)
const staleOrder = ref(false)
const refundable = computed(() => order.value?.refundableFen ?? 0)
const amountFen = computed(() => parseHundredths(refundAmount.value))
const pending = computed(() => props.state.pendingRefundAmounts.get(props.orderId))
const canOpenRefund = computed(() => props.state.paymentEnabled && !!order.value && !staleOrder.value && (pending.value != null || (refundable.value > 0 && order.value.canRefund)))
let active = true
onScopeDispose(() => { active = false })

function updateOrder(item: PaymentOrder) {
  if (!active) return
  order.value = item
  staleOrder.value = false
  emit('update', item)
}

async function loadOrder() {
  if (loading.value) return
  loading.value = true; feedback.value = null
  try {
    const api = await props.state.paymentApi()
    updateOrder(await api.adminPaymentOrder(props.orderId))
  } catch (error) {
    if (active) feedback.value = { type: 'error', text: props.state.explain(error) }
  } finally { loading.value = false }
}
onMounted(async () => { await loadOrder(); if (active && props.openRefund) openRefund() })

function openRefund() {
  if (!canOpenRefund.value || busy.value) return
  refundAmount.value = pending.value == null ? '' : money(pending.value).slice(1)
  refundError.value = ''
  action.value = 'refund'
}

async function confirmAction() {
  if (!action.value || !order.value || busy.value) return
  const refunding = action.value === 'refund'
  const fen = amountFen.value
  if (refunding && (!fen || (pending.value != null ? fen !== pending.value : (!order.value.canRefund || fen > refundable.value)))) {
    refundError.value = '请输入有效退款金额，不得超过本单剩余可退金额。'
    return
  }
  const attempt = props.state.refundAttempt(props.orderId)
  busy.value = true; feedback.value = null; refundError.value = ''
  try {
    const api = await props.state.paymentApi()
    if (refunding && fen != null) {
      const key = attempt.keyFor({ orderId: props.orderId, amountFen: fen })
      props.state.pendingRefundAmounts.set(props.orderId, fen)
      const refund = await api.refundPaymentOrder(props.orderId, fen, key)
      if (!active) return
      attempt.clear(); props.state.pendingRefundAmounts.delete(props.orderId)
      staleOrder.value = true
      action.value = null
      feedback.value = refund.status === 'failed' ? { type: 'error', text: `退款未成功（退款编号：${refund.id}）` }
        : { type: 'success', text: `退款${refund.status === 'succeeded' ? '成功' : '申请已提交，请查单确认进度'}（退款编号：${refund.id}）` }
      try { updateOrder(await api.adminPaymentOrder(props.orderId)) }
      catch { if (active) feedback.value = { type: 'warning', text: `已取得退款回执（退款编号：${refund.id}，${refundStatuses[refund.status]}），详情未更新，请先查单。` } }
    } else {
      updateOrder(await api.refreshPaymentOrder(props.orderId))
      if (!active) return
      feedback.value = { type: 'success', text: '查单完成，请查看当前状态。' }
      action.value = null
    }
  } catch (error) {
    if (!active) return
    const text = props.state.explain(error)
    if (refunding) {
      if (error instanceof ApiError && [400, 401, 403, 404, 409, 422].includes(error.status)) {
        attempt.clear(); props.state.pendingRefundAmounts.delete(props.orderId)
        refundError.value = text
        if (error instanceof ApiError && error.status === 409) {
          try { const api = await props.state.paymentApi(); updateOrder(await api.adminPaymentOrder(props.orderId)) } catch { /* Show the original server conflict. */ }
        }
      } else refundError.value = `${text}。结果未确认，请查单或使用相同金额重试本次操作。`
    } else { feedback.value = { type: 'error', text }; action.value = null }
  } finally { busy.value = false }
}
</script>

<template>
  <a-modal :open="true" title="微信支付订单详情" :width="640" :mask-closable="!action && !busy" :keyboard="!action && !busy" :closable="!action && !busy" @cancel="!busy && emit('close')">
    <a-skeleton v-if="loading" active :paragraph="{ rows: 4 }" />
    <template v-if="order">
      <a-descriptions :column="1" bordered size="small">
        <a-descriptions-item label="订单编号">{{ order.id }}</a-descriptions-item>
        <a-descriptions-item label="用户名">{{ order.username }}</a-descriptions-item>
        <a-descriptions-item label="充值套餐">{{ order.packageName }}</a-descriptions-item>
        <a-descriptions-item label="充值积分">{{ formatPoints(order.points) }}</a-descriptions-item>
        <a-descriptions-item :label="hasPayment(order) ? '实付金额' : '订单金额'">{{ money(order.priceFen) }}</a-descriptions-item>
        <a-descriptions-item label="状态"><a-tag :color="paymentStatusLabel(order.status).color">{{ paymentStatusLabel(order.status).label }}</a-tag></a-descriptions-item>
        <a-descriptions-item v-if="order.merchantOrderNo" label="商户单号">{{ order.merchantOrderNo }}</a-descriptions-item>
        <a-descriptions-item v-if="order.transactionId" label="微信支付交易号">{{ order.transactionId }}</a-descriptions-item>
        <a-descriptions-item label="创建时间">{{ formatBusinessTime(order.createdAt) }}</a-descriptions-item>
        <a-descriptions-item v-if="order.paidAt" label="支付时间">{{ formatBusinessTime(order.paidAt) }}</a-descriptions-item>
        <a-descriptions-item v-if="hasPayment(order)" label="退款金额">已退 {{ money(order.refundedFen) }} · 处理中 {{ money(order.pendingRefundFen) }} · 剩余 {{ money(refundable) }}</a-descriptions-item>
      </a-descriptions>
      <h3 v-if="hasPayment(order)" class="wechat-feedback">退款记录</h3>
      <a-table v-if="order.refunds?.length" :data-source="order.refunds" row-key="id" size="small" :pagination="false" :scroll="{ x: 646 }" table-layout="fixed">
        <a-table-column title="申请时间" :width="166"><template #default="{ record }">{{ formatBusinessTime(record.createdAt) }}</template></a-table-column>
        <a-table-column title="退款编号" data-index="id" :width="190" />
        <a-table-column title="退款金额" :width="100"><template #default="{ record }">{{ money(record.amountFen) }}</template></a-table-column>
        <a-table-column title="对应积分" :width="100"><template #default="{ record }">{{ formatPoints(record.points) }}</template></a-table-column>
        <a-table-column title="状态" :width="90"><template #default="{ record }">{{ refundStatuses[record.status as keyof typeof refundStatuses] ?? '未知状态' }}</template></a-table-column>
      </a-table>
      <p v-else-if="hasPayment(order)" class="muted">暂无退款记录</p>
      <a-alert v-if="refundable > 0 && !order.canRefund" class="wechat-feedback" type="warning" message="当前订单无法发起退款。" show-icon />
      <a-alert v-if="pending != null" class="wechat-feedback" type="warning" message="上一次退款提交结果未确认；请查单或重试同一次退款，不要另行提交。" show-icon />
    </template>
    <a-alert v-if="feedback" class="wechat-feedback" :type="feedback.type" :message="feedback.text" show-icon />
    <template #footer>
      <a-button :disabled="busy" @click="emit('close')">关闭</a-button>
      <a-button v-if="order && state.paymentEnabled" :disabled="busy" @click="action = 'query'">微信查单</a-button>
      <a-button v-else-if="!order" :loading="loading" @click="loadOrder">重新加载</a-button>
      <a-button v-if="canOpenRefund" type="primary" danger :disabled="busy" @click="openRefund">{{ pending != null ? '重试同一退款' : '退款' }}</a-button>
    </template>
  </a-modal>
  <a-modal
    :open="!!action"
    :title="action === 'refund' ? '确认微信原路退款' : '确认查单'"
    :ok-text="action === 'refund' ? '确认退款' : '确认查单'"
    :ok-button-props="{ danger: action === 'refund' }"
    :confirm-loading="busy"
    :mask-closable="!busy" :closable="!busy" :keyboard="!busy" :cancel-button-props="{ disabled: busy }"
    cancel-text="取消"
    @ok="confirmAction"
    @cancel="!busy && (action = null)"
  >
    <div class="wechat-action-body">
      <template v-if="action === 'refund'">
        <p>本单剩余可退 <strong>{{ money(refundable) }}</strong>（已扣除已退款和处理中金额）。</p>
        <a-form layout="vertical" @submit.prevent="confirmAction">
          <a-form-item label="退款金额（元）" required><a-input v-model:value="refundAmount" :disabled="busy || pending != null" inputmode="decimal" placeholder="请输入金额，最多两位小数" @update:value="refundError = ''" /></a-form-item>
        </a-form>
        <p>成功退款会原路退回微信，按订单金额比例扣回对应积分；以服务端结算为准。</p>
        <a-alert v-if="refundError" type="error" :message="refundError" show-icon />
      </template>
      <p v-else>查询微信侧支付与退款结果，并根据已确认的结果同步本单状态。</p>
    </div>
  </a-modal>
</template>

<style scoped>
.wechat-feedback { margin-top: 12px; }
.wechat-action-body { display: grid; gap: 14px; padding-block-end: 8px; }
.wechat-action-body > p { margin: 0; overflow-wrap: anywhere; }
.wechat-action-body :deep(.ant-form-item:last-child) { margin-bottom: 0; }
</style>
