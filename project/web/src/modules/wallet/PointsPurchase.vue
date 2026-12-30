<script setup lang="ts">
import TableAction from '../../components/TableAction.vue'
import RechargeSource from '../../components/RechargeSource.vue'
import { AlipayCircleOutlined, CheckCircleOutlined, WechatOutlined } from '@ant-design/icons-vue'
import { computed, onScopeDispose, ref, watch } from 'vue'
import { ApiError } from '../../api'
import type { PaymentOrder, PaymentPackage, RechargeHistoryItem } from '../../api/payment-types.ts'
import { formatBusinessTime } from '../../shared/business-time.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
import PackageCards from '../payment/PackageCards.vue'
import { hasPayment, money, nativePaymentCode, paymentStatusLabel } from '../payment/presentation.ts'

const props = defineProps<{ state: WorkspaceState }>()
const recordsPage = computed(() => props.state.currentTab === '我的充值记录')
const historyRequest = new AbortController()
const packages = ref<PaymentPackage[]>([])
const history = ref<RechargeHistoryItem[]>([])
const hasHistoryActions = computed(() => props.state.paymentEnabled && history.value.some(record => record.source === 'wechat'))
const openingOrder = ref(false)
const cursor = ref('')
const loading = ref(false)
const packagesSettled = ref(false)
const creating = ref(false)
const detailLoading = ref(false)
const pageError = ref('')
const detailError = ref('')
const paymentOpen = ref(false)
const redeemOpen = ref(false)
const redeemCode = ref('')
const redeemError = ref('')
const redeeming = ref(false)
async function redeemPoints() {
  if (redeeming.value || !redeemCode.value.trim()) return
  redeeming.value = true; redeemError.value = ''
  try {
    const result = await props.state.api.redeemPoints(redeemCode.value.trim())
    redeemOpen.value = false; redeemCode.value = ''
    pageError.value = ''
    props.state.success = `兑换成功，已到账 ${props.state.formatPoints(result.points)} 积分`
  } catch (e) { redeemError.value = props.state.explain(e) } finally { redeeming.value = false }
}
const paymentMethod = ref<'wechat' | 'alipay'>('wechat')
const order = ref<PaymentOrder>()
const now = ref(Date.now())
const code = computed(() => order.value ? nativePaymentCode(order.value, now.value) : '')
const expired = computed(() => order.value && Date.parse(order.value.expiresAt) <= now.value)
const uncertain = computed(() => props.state.pendingOrderPackage)
let disposed = false
let request: AbortController | undefined
let nextPoll = 0

function updateOrder(item: PaymentOrder) {
  order.value = item
  history.value = history.value.map(row => row.source === 'wechat' && row.id === item.id
    ? { ...row, status: item.status, paid_fen: hasPayment(item) ? item.priceFen : undefined } : row)
  if (item.status !== 'pending' || item.codeUrl) props.state.orderRecoveryKeys.delete(item.id)
}
function openPayment(item: PaymentOrder, refresh = true) {
  request?.abort(); request = undefined; detailLoading.value = false
  detailError.value = ''
  paymentMethod.value = 'wechat'
  paymentOpen.value = true
  now.value = Date.now()
  nextPoll = Date.now()
  updateOrder(item)
  if (refresh) void refreshOrder()
}

async function openHistoryOrder(id: string) {
  if (!props.state.paymentEnabled || openingOrder.value) return
  openingOrder.value = true
  pageError.value = ''
  try {
    const api = await props.state.paymentApi()
    const item = await api.paymentOrder(id, historyRequest.signal)
    if (!disposed) openPayment(item, false)
  } catch (error) { if (!disposed) pageError.value = props.state.explain(error) }
  finally { openingOrder.value = false }
}

async function loadPage(more = false) {
  if ((!recordsPage.value && !props.state.paymentEnabled) || loading.value) return
  loading.value = true; pageError.value = ''
  try {
    if (recordsPage.value) {
      const page = await props.state.api.rechargeHistory(more ? cursor.value : '', historyRequest.signal)
      if (disposed) return
      const existing = new Set(history.value.map(item => `${item.source}:${item.id}`))
      history.value = more ? [...history.value, ...page.items.filter(item => !existing.has(`${item.source}:${item.id}`))] : page.items
      cursor.value = page.next_cursor ?? ''
    } else {
      const api = await props.state.paymentApi()
      const page = await api.rechargePackages()
      if (!disposed) packages.value = page.items
    }
  } catch (error) { if (!disposed) pageError.value = props.state.explain(error) }
  finally { loading.value = false; if (!recordsPage.value) packagesSettled.value = true }
}

function historyStatus(record: RechargeHistoryItem) {
  if (record.source === 'wechat') return paymentStatusLabel(record.status)
  return record.status === 'reversed' ? { color: 'default', label: '已冲正' } : { color: 'green', label: '已到账' }
}

async function createOrder(pkg: PaymentPackage) {
  if (!props.state.paymentEnabled || creating.value || (!pkg.enabled && uncertain.value?.id !== pkg.id)) return
  creating.value = true; pageError.value = ''
  const attempt = props.state.orderAttempt
  const owner = props.state.profile?.id
  try {
    const api = await props.state.paymentApi()
    if (disposed || props.state.profile?.id !== owner) return
    const key = attempt.keyFor({ packageId: pkg.id })
    props.state.pendingOrderPackage = pkg
    const item = await api.createPaymentOrder(pkg.id, key, AbortSignal.timeout(25_000))
    if (props.state.profile?.id !== owner) return
    attempt.clear(); props.state.pendingOrderPackage = undefined
    if (item.status === 'pending' && !item.codeUrl) props.state.orderRecoveryKeys.set(item.id, key)
    if (!disposed) openPayment(item)
  } catch (error) {
    if (props.state.profile?.id !== owner) return
    if (error instanceof ApiError && [400, 401, 403, 404, 422].includes(error.status)) {
      attempt.clear(); props.state.pendingOrderPackage = undefined
    }
    if (disposed) return
    pageError.value = props.state.explain(error)
    if (uncertain.value) pageError.value += '。订单提交结果未确认，请重试同一次下单或先查看充值记录，勿重复付款。'
  } finally { creating.value = false }
}

async function refreshOrder({ recover = false, quiet = false } = {}) {
  const item = order.value
  if (!item || !paymentOpen.value || request || disposed) return
  const active = request = new AbortController()
  const timeout = window.setTimeout(() => active.abort(), 20_000)
  if (!quiet) detailLoading.value = true
  const isCurrent = () => !disposed && paymentOpen.value && order.value?.id === item.id && request === active
  try {
    const api = await props.state.paymentApi()
    const key = recover && item.status === 'pending' && !item.codeUrl && Date.parse(item.expiresAt) > Date.now() ? props.state.orderRecoveryKeys.get(item.id) : undefined
    const result = key ? await api.createPaymentOrder(item.packageId, key, active.signal) : await api.paymentOrder(item.id, active.signal)
    if (isCurrent()) { detailError.value = ''; updateOrder(result) }
  } catch (error) {
    if (isCurrent() && !quiet) detailError.value = active.signal.aborted ? '查询超时，请稍后重试。' : props.state.explain(error)
  } finally {
    window.clearTimeout(timeout)
    if (request === active) { request = undefined; detailLoading.value = false; nextPoll = Date.now() + 4_000 }
  }
}

function tick() {
  if (!paymentOpen.value || order.value?.status !== 'pending') return
  now.value = Date.now()
  if (now.value >= nextPoll && document.visibilityState === 'visible') void refreshOrder({ quiet: true })
}
function closePayment() {
  paymentOpen.value = false
  request?.abort(); request = undefined
  detailLoading.value = false; order.value = undefined
}
watch(() => recordsPage.value || props.state.paymentEnabled, enabled => { if (enabled) void loadPage() }, { immediate: true })
const clock = window.setInterval(tick, 1_000)
document.addEventListener('visibilitychange', tick)
onScopeDispose(() => { disposed = true; window.clearInterval(clock); document.removeEventListener('visibilitychange', tick); request?.abort(); historyRequest.abort() })
</script>

<template>
  <a-card v-if="!recordsPage && !state.paymentEnabled" title="购买积分">
    <template #extra><a-space wrap><a-button type="primary" @click="redeemError = ''; redeemOpen = true">兑换积分</a-button><a-button @click="state.chooseTab('我的充值记录')">查看充值记录</a-button></a-space></template>
    <a-alert type="info" message="微信支付暂不可用" description="支付服务可用后可在此购买积分。" show-icon />
  </a-card>
  <a-card v-else-if="!recordsPage" class="points-purchase" data-workspace-collection :data-workspace-collection-settled="packagesSettled ? '' : undefined">
    <template #title>
      <div class="purchase-heading"><h2>购买积分</h2></div>
    </template>
    <template #extra><a-space wrap><a-button type="primary" @click="redeemError = ''; redeemOpen = true">兑换积分</a-button><a-button @click="state.chooseTab('我的充值记录')">查看充值记录</a-button></a-space></template>
    <p class="purchase-note" data-workspace-reveal="content">选择固定积分套餐并通过微信扫码。支付成功后，积分将自动入账。</p>
    <a-alert v-if="pageError" class="wallet-note" type="error" :message="pageError" show-icon />
    <a-button v-if="uncertain" class="wallet-note" :loading="creating" @click="createOrder(uncertain)">重试上次下单</a-button>
    <a-button v-else-if="pageError && !packages.length" @click="loadPage()">重新加载</a-button>
    <a-skeleton v-if="loading && !packages.length" active :paragraph="{ rows: 3 }" />
    <PackageCards v-else-if="!pageError || packages.length" :packages="packages" :busy="creating || !!uncertain" @purchase="createOrder" />
  </a-card>

  <a-card v-else class="purchase-records" title="充值明细">
    <template v-if="state.paymentEnabled" #extra><a-button type="primary" @click="state.chooseTab('购买积分')">购买积分</a-button></template>
    <p class="purchase-note" data-workspace-reveal="content">仅展示当前账号的充值记录。人工充值不计为在线实付。</p>
    <a-alert v-if="pageError" class="wallet-note" type="error" :message="pageError" show-icon />
    <a-button v-if="pageError" class="wallet-note" @click="loadPage()">重新加载</a-button>
    <a-table :loading="loading" :data-source="history" :row-key="(record: RechargeHistoryItem) => `${record.source}:${record.id}`" :pagination="false" :scroll="history.length ? { x: 770 } : undefined" table-layout="fixed">
      <template #emptyText>{{ loading ? '正在读取…' : pageError ? '充值记录暂不可用' : '暂无充值记录' }}</template>
      <a-table-column key="createdAt" title="充值时间" :width="166"><template #default="{ record }">{{ formatBusinessTime(record.created_at) }}</template></a-table-column>
      <a-table-column key="source" title="充值类型" :width="112"><template #default="{ record }"><RechargeSource :source="record.source" /></template></a-table-column>
      <a-table-column key="packageName" title="套餐" ellipsis><template #default="{ record }">{{ record.package_name ?? '—' }}</template></a-table-column>
      <a-table-column key="points" title="积分" align="right" :width="96"><template #default="{ record }">{{ state.formatPoints(record.points) }}</template></a-table-column>
      <a-table-column key="paidAmount" title="实付金额" align="right" :width="96"><template #default="{ record }">{{ record.paid_fen == null ? '—' : money(record.paid_fen) }}</template></a-table-column>
      <a-table-column key="status" title="状态" :width="80">
        <template #default="{ record }"><a-tag :color="historyStatus(record).color">{{ historyStatus(record).label }}</a-tag><div v-if="record.recovered_points != null" class="muted">扣回 {{ state.formatPoints(record.recovered_points) }}</div></template>
      </a-table-column>
       <a-table-column v-if="hasHistoryActions" key="actions" title="操作" fixed="right" :width="104"><template #default="{ record }">
        <template v-if="record.source === 'wechat' && state.paymentEnabled">
          <TableAction v-if="record.status === 'pending' && Date.parse(record.expires_at) > Date.now()" label="继续支付" tone="primary" :disabled="openingOrder" @click="openHistoryOrder(record.id)" />
          <TableAction v-else label="查看订单详情" text="详情" tone="view" :disabled="openingOrder" @click="openHistoryOrder(record.id)" />
        </template>
        <span v-else>—</span>
      </template></a-table-column>
    </a-table>
    <a-button v-if="cursor" class="more" :loading="loading" @click="loadPage(true)">加载更多</a-button>
  </a-card>

  <a-modal :open="redeemOpen" title="兑换积分" :confirm-loading="redeeming" :mask-closable="false" @ok="redeemPoints" @cancel="!redeeming && (redeemOpen = false)">
    <div class="redeem-form">
      <a-form layout="vertical" @submit.prevent="redeemPoints">
        <a-form-item label="充值码"><a-input v-model:value="redeemCode" placeholder="请输入充值码" @press-enter="redeemPoints" /></a-form-item>
      </a-form>
      <a-alert v-if="redeemError" type="error" :message="redeemError" show-icon />
    </div>
  </a-modal>
  <a-modal :open="paymentOpen" title="积分购买 · 订单详情" :mask-closable="false" width="520px" @cancel="closePayment">
    <template v-if="order">
      <a-tabs v-model:active-key="paymentMethod" aria-label="支付方式">
        <a-tab-pane key="wechat">
          <template #tab><WechatOutlined aria-hidden="true" />微信支付</template>
          <div v-if="order.status === 'pending'" class="payment-panel">
            <template v-if="code">
              <a-qrcode :value="code" type="svg" :size="188" :bordered="false" include-margin color="#000000" bg-color="#ffffff" role="img" aria-label="微信支付二维码" />
              <p>请使用微信「扫一扫」付款。支付后请等待积分到账确认。</p>
              <p>二维码有效期至 {{ formatBusinessTime(order.expiresAt) }}</p>
            </template>
            <p v-else-if="expired">二维码已过期，请勿继续付款。若已付款，请刷新确认结果。</p>
            <p v-else>付款二维码暂未就绪，可稍后刷新同一订单。</p>
          </div>
          <div v-else-if="order.status === 'paid'" class="payment-panel payment-success">
            <CheckCircleOutlined aria-hidden="true" /> 支付成功，积分已到账。
          </div>
          <div v-else class="payment-panel">此订单当前{{ paymentStatusLabel(order.status).label }}，无需付款。</div>
        </a-tab-pane>
        <a-tab-pane key="alipay">
          <template #tab><AlipayCircleOutlined aria-hidden="true" />支付宝</template>
          <div class="payment-panel">暂不支持支付宝，请使用微信支付。</div>
        </a-tab-pane>
      </a-tabs>
      <div class="order-summary">
        <h3>付款明细</h3>
        <dl>
          <div><dt>订单编号</dt><dd>{{ order.id }}</dd></div>
          <div><dt>套餐</dt><dd>{{ order.packageName }}</dd></div>
          <div><dt>套餐积分</dt><dd>{{ order.points.toLocaleString('zh-CN') }} 积分</dd></div>
          <div><dt>基础售价</dt><dd>{{ money(order.basePriceFen) }}</dd></div>
          <div><dt>平台手续费</dt><dd>{{ money(order.serviceFeeFen) }}</dd></div>
          <div class="bill-total">
            <dt>应付合计</dt><dd><strong>{{ money(order.priceFen) }}</strong></dd>
          </div>
          <div v-if="hasPayment(order)"><dt>实付金额</dt><dd>{{ money(order.priceFen) }}</dd></div>
          <div v-if="order.refundedFen > 0"><dt>累计已退款</dt><dd>{{ money(order.refundedFen) }}</dd></div>
          <div><dt>订单状态</dt><dd aria-live="polite"><a-tag :color="paymentStatusLabel(order.status).color">{{ paymentStatusLabel(order.status).label }}</a-tag></dd></div>
        </dl>
      </div>
      <a-alert v-if="detailError" class="more" type="error" :message="detailError" show-icon />
    </template>
    <template #footer>
      <a-button @click="closePayment">关闭</a-button>
      <a-button :loading="detailLoading" @click="refreshOrder({ recover: true })">刷新订单状态</a-button>
    </template>
  </a-modal>
</template>

<style scoped>
.points-purchase, .purchase-records { margin-bottom: 16px; }
.purchase-heading { display: flex; align-items: center; gap: 10px; }
.purchase-heading h2 { margin: 0; color: var(--pro-text); font-size: 16px; font-weight: 650; }
.purchase-note { margin: 0 0 14px; color: var(--pro-muted); }
.payment-panel { display: grid; min-height: 148px; place-content: center; justify-items: center; gap: 8px; padding: 12px; border: 1px dashed var(--pro-control-line); border-radius: 8px; color: var(--pro-muted); background: var(--pro-subtle); text-align: center; }
.payment-panel p { margin: 0; }
.payment-success { color: var(--pro-good); }
.payment-success :deep(.anticon) { font-size: 24px; }
.order-summary { margin-top: 16px; }
.order-summary h3 { margin: 0 0 8px; color: var(--pro-text); font-size: 14px; }
.order-summary dl { display: grid; gap: 6px; margin: 0; }
.order-summary dl > div { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, auto); column-gap: 12px; align-items: center; }
.order-summary dt { color: var(--pro-muted); }
.order-summary dd { margin: 0; color: var(--pro-text); font-variant-numeric: tabular-nums; overflow-wrap: anywhere; text-align: end; }
.order-summary dd :deep(.ant-tag) { margin-inline-end: 0; }
.order-summary .bill-total { margin-block: 4px; padding-block: 10px; border-block-start: 1px solid var(--pro-line); }
.order-summary .bill-total dt { color: var(--pro-text); }
.order-summary .bill-total dd { font-size: 17px; }
</style>

<style scoped>
.redeem-form { display: grid; gap: 14px; }
</style>
