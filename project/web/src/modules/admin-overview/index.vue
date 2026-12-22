<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { ApiError } from '../../api'
import type { AdminOverviewAiPressure, AdminOverviewHistory, AdminOverviewLive, AdminOverviewWorkerLaneKind } from '../../api/types'
import EChart from '../../components/EChart.vue'
import ModelIcon from '../../components/ModelIcon.vue'
import GenerationFlow from '../admin-generations/GenerationFlow.vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { formatBusinessTime as time } from '../../shared/business-time.ts'
import { activityChart, aiPressureChart, businessQueueChart, capabilityCount, capabilityKeys, capabilityName, dollarsChart, pointsChart, rankChart, rankSwatch } from './charts'
import { availableHistory, businessQueueStages, count, decimal, gib, lastCoveredDay, percent, percentValue, platformQueueWait, pressureLatency, pressureTimeoutRate, ratioPercent, totalCalls, validCount } from './presentation'

const props = defineProps<{ state: WorkspaceState }>()
const options = [1, 7, 30] as const
type Days = typeof options[number]
const refreshPeriod = 5_000

const days = ref<Days>(7)
const live = shallowRef<AdminOverviewLive | null>(null)
const historyData = shallowRef<AdminOverviewHistory | null>(null)
const receivedAt = ref('')
const liveReceivedAt = ref('')
const refreshSeconds = ref<number | null>(null)
let nextRefreshAt = 0
const error = ref('')
const loading = ref(false)
const historyLoading = ref(false)
const historyError = ref('')
let request: AbortController | undefined
let historyRequest: AbortController | undefined
let timer: number | undefined
let overviewRefreshQueued = false

const pressure = shallowRef<AdminOverviewAiPressure | null>(null)
const pressureLoading = ref(false)
const pressureError = ref(false)
const pressureOption = computed(() => aiPressureChart(pressure.value))
let pressureRequest: AbortController | undefined

const queue = computed(() => live.value?.queue)
const queueOption = computed(() => businessQueueChart(queue.value))
const queueLabel = computed(() => `实时业务队列：${businessQueueStages(queue.value).map(({ key, label }) => `${label} ${count(queue.value?.[key])}`).join('，')}`)
const settlementDetails = [
  { key: 'billing_awaiting_bill', label: '等上游账单' },
  { key: 'billing_awaiting_evidence', label: '等计费凭证' },
  { key: 'flow_billing_ready', label: '待核算' },
  { key: 'billing_pending', label: '待入账' },
] as const
const queueHelp = '平台排队任务已接收但未向上游发送，不计入上游排队或结算。文本流首次向下游成功转发后就计入处理中；异步任务从上游受理起计入，包含上游排队。待核算指响应计费数据已齐、尚未完成后台核算；待入账指应扣金额已确认、尚未入账。等账单超时和账单金额不一致可能是同一批任务，不能相加。0 表示没有任务，— 表示未取得该项数据。'
const pressureHelp = '仅统计当前 API 进程。下游是用户侧业务和模型网关请求，不含运营端和健康检查；上游是本进程向模型供应商发出的 HTTP 请求，包括后台轮询、对账和目录请求。每 5 秒按请求开始时间计数，快速完成的请求也会计入。P95 至少需要 5 个完成样本；超时率按已完成请求计算。'
const pressureDirections = computed(() => [
  { label: '下游', sample: pressure.value?.downstream },
  { label: '上游', sample: pressure.value?.upstream },
])
const worker = computed(() => live.value?.runtime?.worker)
const workerStates = { idle: '空闲', busy: '执行中', stale: '心跳已超时', restarting: '重启中', not_configured: '未启用' }
const workerLaneLabels: Record<AdminOverviewWorkerLaneKind, string> = {
  generation_dispatch: '生成派发', delivery_query: '交付查询', delivery_deadline: '交付超时收尾',
  regular_settlement: '常规结算', ledger_audit: '异常账单补查',
}
const workerErrorLabels: Record<string, string> = {
  reconciliation_scan_failed: '扫描待办失败',
  submission_timeout_scan_failed: '扫描提交超时任务失败',
  submission_timeout_finalize_failed: '处理提交超时任务失败',
  upstream_scope_unavailable: '上游凭证或服务范围不可用',
  ledger_http_status: '上游账单接口返回异常状态',
  reconciliation_pending: '账单核对暂未完成',
  worker_task_failed: '处理任务失败',
}
const workerActionPending = ref(false)
const workerActionMessage = ref('')
const workerActionError = ref('')
const host = computed(() => live.value?.host)
const hasHostSample = computed(() => percentValue(host.value?.cpu_percent) || percentValue(host.value?.memory_percent) || percentValue(host.value?.disk_percent) || validCount(host.value?.memory_total_bytes) || validCount(host.value?.memory_used_bytes))
const history = computed(() => availableHistory(historyData.value))
const trend = computed(() => Array.isArray(history.value?.trend) ? history.value.trend : [])
const historyChartKey = computed(() => `${days.value}:${trend.value.map(day => day.date).join(',')}`)
const cutoffDay = computed(() => lastCoveredDay(history.value?.generated_at))
const isCovered = (date: string) => !!cutoffDay.value && date <= cutoffDay.value
const coveredTrend = computed(() => trend.value.filter(day => isCovered(day.date)))
const calls = computed(() => totalCalls(coveredTrend.value))
type PanelView = 'chart' | 'list'
const panelViews = [{ label: '图形', value: 'chart' }, { label: '列表', value: 'list' }]
const trendView = ref<PanelView>('chart')
const rankingView = ref<PanelView>('chart')
const financeView = ref<PanelView>('chart')
const activityOption = computed(() => activityChart(trend.value, isCovered, 'calls'))
const shownCapabilities = computed(() => capabilityKeys(trend.value, isCovered))
const incompleteActivity = computed(() => coveredTrend.value.some(day => !validCount(day.calls) || !day.calls_by_type))
const rankSource = computed(() => history.value?.model_rankings?.calls ?? history.value?.models)
const ranking = computed(() => coveredTrend.value.length && Array.isArray(rankSource.value) ? rankSource.value.slice(0, 10) : [])
const rankOption = computed(() => rankChart(ranking.value, 'calls'))
const finance = computed(() => coveredTrend.value.length ? history.value?.finance : undefined)
const pointsOption = computed(() => pointsChart(trend.value, isCovered))
const dollarsOption = computed(() => dollarsChart(trend.value, isCovered))
const incompletePoints = computed(() => coveredTrend.value.some(day => day.charged_points == null || day.refunded_points == null))
const metrics = computed(() => [
  { label: '模型调用', value: count(calls.value), unit: '次', note: '按调用记录创建日统计', tone: 'calls' },
  { label: '用户净消耗', value: decimal(finance.value?.net_points), unit: '积分', note: '实扣积分减去退款', tone: 'points' },
  { label: '已核实上游净消耗', value: decimal(finance.value?.matched_upstream_usd), unit: '元', note: '仅含可比对的任务', tone: 'cost' },
  { label: '利润', value: decimal(finance.value?.verified_difference_usd), unit: '元', note: '按 1 元 = 1 积分，扣除上游净成本', tone: 'margin' },
])
const links = [
  { tab: '生成任务', label: '任务执行', note: '查看任务状态与结算详情' },
  { tab: '模型配置', label: '模型配置', note: '查看报价、平台售价与上下架' },
  { tab: '用户管理', label: '用户管理', note: '查看用户及积分账户' },
  { tab: '充值记录', label: '充值记录', note: '核对充值与冲正' },
  { tab: '激活码', label: '激活码', note: '管理激活和兑换记录' },
  { tab: 'Skill 工作台', label: 'Skill 工作台', note: '查看目录和实际调用记录' },
  { tab: '邀请关系', label: '邀请关系', note: '查看用户绑定关系' },
]

const historyDelay = computed(() => {
  const refreshed = Date.parse(receivedAt.value)
  const generated = Date.parse(history.value?.generated_at ?? '')
  return Number.isFinite(refreshed) && Number.isFinite(generated) && refreshed - generated > 45 * 60_000
})
const historyMessage = computed(() => {
  if (history.value) {
    if (!coveredTrend.value.length) return '最近成功批次尚未覆盖所选日期。'
    const messages = []
    if (historyDelay.value) messages.push('最近成功批次的统计截至时间距本次读取已超过 45 分钟。')
    if (coveredTrend.value.length < days.value) messages.push('最近成功批次尚未覆盖所选范围的所有日期，汇总仅含已覆盖日期。')
    return messages.join(' ')
  }
  if (historyLoading.value && !historyData.value) return '正在读取所选日期的历史统计…'
  if (historyError.value) return ''
  if (historyData.value?.stats?.generated_at === null) return '尚无成功聚合，等待服务端写入首批统计后显示。'
  return '历史统计暂不可用。'
})

async function load() {
  if (request) return
  const controller = new AbortController()
  request = controller
  loading.value = true
  const deadline = window.setTimeout(() => controller.abort(), 12_000)
  try {
    const response = await props.state.api.adminOverviewLive(controller.signal)
    if (request !== controller) return
    controller.signal.throwIfAborted()
    if (!response || typeof response !== 'object' || !('host' in response) || !('queue' in response)) {
      throw new Error('服务器返回了无效的实时监控数据')
    }
    live.value = response
    liveReceivedAt.value = new Date(Date.now()).toISOString()
    error.value = ''
  } catch (cause) {
    if (request !== controller) return
    error.value = controller.signal.aborted ? '读取实时监控超时，请稍后重试。' : cause instanceof Error ? cause.message : '无法加载实时监控。'
    if (cause instanceof ApiError && (cause.status === 401 || cause.status === 403)) {
      live.value = null
      liveReceivedAt.value = ''
      historyRequest?.abort()
      historyRequest = undefined
      historyLoading.value = false
      historyData.value = null
      if (cause.status === 401) await props.state.refreshProfile()
    }
  } finally {
    window.clearTimeout(deadline)
    if (request === controller) {
      request = undefined
      loading.value = false
      if (overviewRefreshQueued) {
        overviewRefreshQueued = false
        void load()
      }
    }
  }
}
async function loadHistory() {
  if (historyRequest) return
  const controller = new AbortController()
  historyRequest = controller
  historyLoading.value = true
  historyError.value = ''
  const deadline = window.setTimeout(() => controller.abort(), 12_000)
  try {
    const response = await props.state.api.adminOverviewHistory(days.value, controller.signal)
    if (historyRequest !== controller) return
    controller.signal.throwIfAborted()
    if (!response || typeof response !== 'object' || !('stats' in response)) {
      throw new Error('服务器返回了无效的历史统计数据')
    }
    historyData.value = response
    receivedAt.value = new Date().toISOString()
  } catch (cause) {
    if (historyRequest !== controller) return
    historyError.value = controller.signal.aborted ? '读取历史统计超时，请稍后重试。' : cause instanceof Error ? cause.message : '无法加载历史统计。'
    if (cause instanceof ApiError && (cause.status === 401 || cause.status === 403)) historyData.value = null
  } finally {
    window.clearTimeout(deadline)
    if (historyRequest === controller) {
      historyRequest = undefined
      historyLoading.value = false
    }
  }
}
async function loadPressure() {
  if (pressureRequest) return
  const controller = new AbortController()
  pressureRequest = controller
  pressureLoading.value = true
  const deadline = window.setTimeout(() => controller.abort(), 12_000)
  try {
    const response = await props.state.api.adminOverviewAiPressure(controller.signal)
    if (pressureRequest !== controller) return
    controller.signal.throwIfAborted()
    if (response?.scope !== 'local_process' || !response.sampled_at || time(response.sampled_at) === '—') {
      throw new Error('服务器返回了无效的 API 压力数据')
    }
    pressure.value = response
    pressureError.value = false
  } catch (cause) {
    if (pressureRequest !== controller) return
    pressureError.value = true
    if (cause instanceof ApiError && (cause.status === 401 || cause.status === 403)) pressure.value = null
  } finally {
    window.clearTimeout(deadline)
    if (pressureRequest === controller) {
      pressureRequest = undefined
      pressureLoading.value = false
    }
  }
}
function refreshAfterWorkerAction() {
  if (request) overviewRefreshQueued = true
  else void load()
}
async function controlWorker(action: 'run' | 'restart') {
  if (workerActionPending.value || !worker.value?.control_available) return
  workerActionPending.value = true
  workerActionMessage.value = ''
  workerActionError.value = ''
  try {
    if (action === 'run') await props.state.api.triggerAdminWorker()
    else await props.state.api.restartAdminWorker()
    workerActionMessage.value = action === 'run' ? '已提交立即执行请求' : '重启请求已受理'
    refreshAfterWorkerAction()
  } catch (cause) {
    workerActionError.value = cause instanceof Error ? cause.message : 'Worker 操作失败'
    refreshAfterWorkerAction()
  } finally {
    workerActionPending.value = false
  }
}
function chooseDays(next: Days) {
  if (days.value === next) return
  historyRequest?.abort()
  historyRequest = undefined
  days.value = next
  historyData.value = null
  receivedAt.value = ''
  void loadHistory()
}
function refreshLive(now: number) {
  nextRefreshAt = now + refreshPeriod
  refreshSeconds.value = Math.ceil((nextRefreshAt - Date.now()) / 1_000)
  void load()
  void loadPressure()
}
function syncVisibility() {
  if (document.visibilityState === 'visible') refreshLive(Date.now())
  else refreshSeconds.value = null
}
function tickRefresh() {
  if (document.visibilityState !== 'visible') return
  const now = Date.now()
  const remaining = nextRefreshAt - now
  if (remaining <= 0) refreshLive(now - (-remaining % refreshPeriod))
  else refreshSeconds.value = Math.ceil(remaining / 1_000)
}
onMounted(() => {
  syncVisibility()
  void loadHistory()
  timer = window.setInterval(tickRefresh, 1_000)
  document.addEventListener('visibilitychange', syncVisibility)
})
onBeforeUnmount(() => {
  request?.abort()
  request = undefined
  historyRequest?.abort()
  historyRequest = undefined
  pressureRequest?.abort()
  pressureRequest = undefined
  window.clearInterval(timer)
  document.removeEventListener('visibilitychange', syncVisibility)
})
</script>

<template>
  <div class="ops-dashboard">
    <header class="ops-heading">
      <div>
        <div class="page-eyebrow">OPERATIONS / 工作空间</div>
        <h1>运营总览</h1>
        <p class="muted">查看实时任务队列、API 压力与节点资源，按日追踪模型调用及已核实的消耗差额。</p>
      </div>
    </header>

    <section class="ops-group live-section" aria-labelledby="ops-live">
    <header class="section-heading group-heading">
      <div><h2 id="ops-live">实时监控</h2><p class="muted">页面可见时每 5 秒刷新 · 不受历史日期范围影响</p></div>
      <div class="live-clock">
        <span>{{ refreshSeconds === null ? '自动刷新已暂停' : loading || pressureLoading ? '正在刷新…' : `${refreshSeconds} 秒后刷新` }}</span>
        <span class="muted" title="最近一次成功读取实时快照的时间">数据时刻 <time v-if="liveReceivedAt" :datetime="liveReceivedAt">{{ time(liveReceivedAt) }}</time><template v-else>—</template></span>
      </div>
    </header>
    <a-alert v-if="error" type="error" show-icon message="实时监控读取失败"
      :description="live ? `${error} 保留上次读取的实时数据。` : error" />
    <div class="live-grid">
      <section class="ops-block queue-block" aria-labelledby="ops-queue">
        <header class="section-heading" data-workspace-reveal="content">
          <div class="live-title">
            <h3 id="ops-queue">实时任务队列</h3>
            <a-tooltip :title="queueHelp" :trigger="['hover', 'focus']">
              <button type="button" class="live-help" aria-label="实时业务队列统计说明" aria-describedby="ops-queue-help">?</button>
            </a-tooltip>
            <span id="ops-queue-help" hidden>{{ queueHelp }}</span>
          </div>
          <a-tag :color="queue && !error ? 'processing' : 'default'">{{ error && queue ? '上次读取' : queue ? '实时快照' : '快照不可用' }}</a-tag>
        </header>
        <button v-if="validCount(queue?.platform_queued)" class="platform-queue-drilldown" type="button"
          @click="state.openQueueTasks({ status: 'platform_queued' })">
          <span>平台排队 <strong>{{ count(queue?.platform_queued) }}</strong></span>
          <span class="muted">最老等待 {{ platformQueueWait(queue?.oldest_platform_queued_at, queue?.platform_queue_sampled_at) }}</span>
          <span class="platform-queue-link">查看排队任务 →</span>
        </button>
        <div class="live-chart-slot queue-chart-slot" data-workspace-reveal="content">
          <EChart v-if="queueOption" class="chart-stage" :option="queueOption" :label="queueLabel" height="fill" />
          <p v-else class="live-chart-placeholder muted">{{ loading && !live ? '正在读取队列…' : queue ? 'API 未返回当前版本的任务状态计数。' : '未取得任务队列快照，不能视为 0 单。' }}</p>
        </div>
        <dl v-if="queue" class="queue-settlement" aria-label="结算明细" data-workspace-reveal="content">
          <div v-for="{ key, label } in settlementDetails" :key="key"><dt>{{ label }}</dt><dd>{{ count(queue[key]) }}</dd></div>
        </dl>
        <dl class="queue-timeouts" aria-label="异常监控" data-workspace-reveal="content">
          <div><dt>提交待确认超 <span class="queue-timeout-duration">15 分钟</span></dt><dd>{{ count(queue?.submit_unknown_stale) }}</dd></div>
          <div><dt>待入账超 <span class="queue-timeout-duration">30 分钟</span></dt><dd>{{ count(queue?.settlement_pending_stale) }}</dd></div>
          <div><dt>等上游账单超 <span class="queue-timeout-duration">30 分钟</span></dt><dd>{{ count(queue?.billing_awaiting_bill_stale) }}</dd></div>
          <div><dt>账单金额不一致</dt><dd>{{ count(queue?.billing_mismatch) }}</dd></div>
        </dl>
      </section>

      <section class="ops-block pressure-card" aria-labelledby="ops-pressure">
        <header class="section-heading">
          <div>
            <div class="live-title">
              <h3 id="ops-pressure">API 压力</h3>
              <a-tooltip :title="pressureHelp" :trigger="['hover', 'focus']">
                <button type="button" class="live-help" aria-label="API 压力统计说明" aria-describedby="ops-pressure-help">?</button>
              </a-tooltip>
              <span id="ops-pressure-help" hidden>{{ pressureHelp }}</span>
            </div>
            <p class="muted">当前 API 进程</p>
          </div>
          <a-tag v-if="pressureError && pressure" color="default">上次读取</a-tag>
        </header>
        <dl class="pressure-active" data-workspace-reveal="content" aria-label="上下游请求概况">
          <template v-for="{ label, sample } in pressureDirections" :key="label">
            <div><dt>{{ label }}并发</dt><dd>{{ count(sample?.active.total) }}</dd></div>
            <div><dt :title="`${label}近 5 分钟请求数`">{{ label }}请求</dt><dd>{{ count(sample?.requests) }}</dd></div>
          </template>
        </dl>
        <div class="pressure-trend">
          <h4>近 5 分钟 · 每 5 秒请求数</h4>
        </div>
         <div class="live-chart-slot pressure-chart-slot" data-workspace-reveal="content">
           <EChart v-if="pressureOption" class="chart-stage" :option="pressureOption" label="最近 5 分钟上下游每 5 秒请求数" height="fill" />
           <p v-else class="live-chart-placeholder muted">{{ pressureLoading && !pressure && !pressureError ? '正在读取 API 压力…' : pressure ? '暂无上下游请求趋势' : 'API 压力暂不可用' }}</p>
         </div>
        <dl class="pressure-stats" data-workspace-reveal="content" aria-label="近 5 分钟延迟与超时">
          <template v-for="{ label, sample } in pressureDirections" :key="label">
            <div><dt>{{ label }} P95</dt><dd class="pressure-latency" :title="sample?.p95_ms == null ? undefined : `${sample.p95_ms} ms`">{{ pressureLatency(sample?.p95_ms) }}</dd></div>
            <div><dt>{{ label }}超时率</dt><dd>{{ pressureTimeoutRate(sample?.timeout_rate) }}</dd></div>
          </template>
        </dl>
         <p v-if="pressure" class="muted footnote sample-meta">
           <span class="sample-time">采样于 <time :datetime="pressure.sampled_at">{{ time(pressure.sampled_at) }}</time></span>
           <span v-if="pressureError">刷新失败</span>
         </p>
      </section>

      <section class="ops-block host-card" aria-labelledby="ops-host">
        <header class="section-heading">
          <div>
            <h3 id="ops-host">服务器资源</h3>
            <p class="muted">当前 API 节点，不代表集群资源</p>
          </div>
        </header>
        <dl class="resource-list" data-workspace-reveal="content">
          <div class="resource-metric">
            <dt>CPU 使用率</dt><dd>{{ percent(host?.cpu_percent) }}</dd>
            <meter v-if="percentValue(host?.cpu_percent)" min="0" max="100" :value="host.cpu_percent" aria-label="CPU 使用率" />
          </div>
          <div class="resource-metric">
            <dt>内存使用率</dt><dd>{{ percent(host?.memory_percent) }}</dd>
            <meter v-if="percentValue(host?.memory_percent)" min="0" max="100" :value="host.memory_percent" aria-label="内存使用率" />
             <dd class="resource-capacity muted"><span>已用 {{ gib(host?.memory_used_bytes) }}</span><span>总量 {{ gib(host?.memory_total_bytes) }}</span></dd>
          </div>
          <div class="resource-metric">
            <dt>磁盘使用率</dt><dd>{{ percent(host?.disk_percent) }}</dd>
            <meter v-if="percentValue(host?.disk_percent)" min="0" max="100" :value="host.disk_percent" aria-label="磁盘使用率" />
             <dd class="resource-capacity muted"><span>已用 {{ gib(host?.disk_used_bytes) }}</span><span>总量 {{ gib(host?.disk_total_bytes) }}</span></dd>
          </div>
        </dl>
         <p class="muted footnote sample-meta host-sample">
           <span v-if="hasHostSample && host?.sampled_at" class="sample-time">采样于 <time :datetime="host.sampled_at">{{ time(host.sampled_at) }}</time></span>
           <span v-else>暂无有效采样时间</span>
           <span v-if="!percentValue(host?.cpu_percent) || !percentValue(host?.memory_percent) || !percentValue(host?.disk_percent)">缺失指标显示为 —</span>
         </p>
      </section>
        <GenerationFlow class="live-flow" :queue="queue" />
    </div>

    <section class="ops-block worker-status" aria-labelledby="ops-worker">
        <header class="worker-header">
           <h3 id="ops-worker">本 API 节点后台执行</h3>
          <div class="worker-controls"><a-space wrap>
              <a-button size="small" :loading="workerActionPending" :disabled="!worker?.control_available || worker?.restarting" @click="controlWorker('run')">立即执行</a-button>
              <a-popconfirm title="确认重启本 API 节点的对账 Worker？" description="只重启本节点对账与交付相关 Worker，不影响生成派发。等待当前处理退出后再启动。" ok-text="确认重启" cancel-text="取消" @confirm="controlWorker('restart')">
                <a-button size="small" :loading="workerActionPending || worker?.restarting" :disabled="!worker?.control_available">重启 Worker</a-button>
              </a-popconfirm>
            </a-space><span v-if="!worker?.control_available" class="muted footnote">当前实例未启用可控 Worker。</span>
          </div>
        </header>
        <p class="muted footnote">立即执行触发本节点交付查询及其超时预处理、常规结算和已启用的账单补查；重启仅作用于本节点对账与交付 Worker。两者均不控制生成派发。</p>
        <div v-if="worker?.lanes?.length" class="worker-lane-list" data-workspace-reveal="content" aria-label="本节点 Worker 执行详情">
          <article v-for="lane in worker.lanes" :key="lane.kind" class="worker-lane">
            <h4>{{ workerLaneLabels[lane.kind] ?? '其他 Worker' }}</h4>
            <div class="worker-metadata">
              <p><a-tag :color="lane.state === 'stale' ? 'orange' : lane.state === 'busy' ? 'processing' : 'default'">{{ workerStates[lane.state] ?? '状态未知' }}</a-tag>
                本节点执行 {{ count(lane.active) }} 个</p>
              <p class="muted">最近心跳：{{ time(lane.heartbeat_at) }}</p>
              <p v-if="lane.last_error" class="worker-last-error" :class="{ 'worker-error-recovered': lane.last_error.recovered_at }">
                <strong>{{ lane.last_error.recovered_at ? '历史扫描异常（已恢复）：' : '最近错误：' }}</strong>{{ workerErrorLabels[lane.last_error.code] ?? 'Worker 执行异常' }} · {{ time(lane.last_error.occurred_at) }}
              </p>
              <p v-else class="muted">最近错误：暂无记录</p>
            </div>
          </article>
          <p class="muted">执行数只统计本节点正在处理的任务，不是上方实时业务队列的全站待办数。</p>
        </div>
        <div class="worker-metadata" data-workspace-reveal="content">
          <template v-if="!worker?.lanes?.length">
          <p><a-tag :color="worker?.state === 'stale' ? 'orange' : worker?.state === 'busy' ? 'processing' : 'default'">{{ worker ? workerStates[worker.state] ?? '状态未知' : '暂无观测' }}</a-tag>
            <template v-if="worker?.state === 'idle' || worker?.state === 'busy'">活跃对账循环 {{ count(worker.active) }} 个</template>
          </p>
           <p class="muted footnote">最近心跳：{{ time(worker?.heartbeat_at) }} · 仅显示此 API 进程内的后台执行状态。</p>
           <p v-if="worker?.last_error" class="worker-last-error" :class="{ 'worker-error-recovered': worker.last_error.recovered_at }" role="status"><strong>{{ worker.last_error.recovered_at ? '历史扫描异常（已恢复）：' : '最近错误：' }}</strong>{{ workerErrorLabels[worker.last_error.code] ?? 'Worker 执行异常' }} · {{ time(worker.last_error.occurred_at) }}</p>
          <p v-else class="muted footnote">最近错误：暂无记录</p>
          </template>
          <p v-if="workerActionMessage" class="muted footnote" role="status">{{ workerActionMessage }}，稍后刷新状态确认。</p>
          <p v-if="workerActionError" class="worker-last-error" role="alert">{{ workerActionError }}</p>
        </div>
    </section>

    </section>

    <section class="ops-group" aria-labelledby="ops-history" :aria-busy="historyLoading">
    <header class="section-heading group-heading">
      <div><h2 id="ops-history">历史统计</h2><p class="muted">以下指标、趋势、排行和财务图表共用此日期范围</p></div>
      <a-space wrap role="group" aria-label="历史统计日期范围">
        <a-button v-for="option in options" :key="option" :type="days === option ? 'primary' : 'default'"
          :aria-pressed="days === option" @click="chooseDays(option)">{{ option === 1 ? '今日' : `近 ${option} 天` }}</a-button>
        <a-button :disabled="historyLoading" @click="loadHistory">刷新统计</a-button>
      </a-space>
    </header>
    <a-alert v-if="historyError" type="error" show-icon message="历史统计读取失败" :description="historyError" />
    <section class="ops-block" aria-labelledby="ops-kpis">
      <header class="section-heading">
        <div><h3 id="ops-kpis">核心指标</h3><p class="muted">每 30 分钟聚合入库 · 最近成功批次截至 {{ time(history?.generated_at) }}</p></div>
      </header>
      <p v-if="historyMessage" class="muted footnote" role="status">{{ historyMessage }}</p>
       <div class="stat-grid" data-workspace-reveal="content">
        <article v-for="metric in metrics" :key="metric.label" class="stat-tile" :class="metric.tone">
          <h4>{{ metric.label }}</h4>
          <p class="stat-value">{{ metric.value }} <small v-if="metric.value !== '—'">{{ metric.unit }}</small></p>
          <p class="stat-note">{{ metric.note }}</p>
        </article>
      </div>
    </section>

    <div class="analysis-grid">
      <section class="ops-block" aria-labelledby="ops-trend">
        <header class="section-heading">
           <div><h3 id="ops-trend">每日使用趋势</h3><p class="muted">按日统计调用记录 · 截至最近成功批次</p></div>
        </header>
         <div class="analysis-controls" data-workspace-reveal="content">
           <a-segmented v-model:value="trendView" :options="panelViews" aria-label="每日使用趋势展示方式" />
        </div>
         <div :key="trendView" class="analysis-viewport" data-workspace-reveal="content">
          <p v-if="!trend.length" class="empty-copy">{{ history ? '该范围内没有每日明细。' : '— 暂无可展示的历史数据' }}</p>
          <template v-else-if="trendView === 'chart'">
            <EChart v-if="activityOption" :key="historyChartKey" class="chart-stage" :option="activityOption" label="每日分类调用堆叠图与调用总量，数值可切换列表查看" :height="300" />
            <p v-else class="empty-copy">— 暂无可展示的历史数据</p>
          </template>
          <div v-else class="chart-scroll" data-local-table-scroll tabindex="0" role="region" aria-label="每日调用统计明细">
              <table>
                 <thead><tr><th scope="col">日期</th><th scope="col">调用总量</th><th v-for="key in shownCapabilities" :key="key" scope="col">{{ capabilityName(key) }}调用</th></tr></thead>
                <tbody><tr v-for="day in trend" :key="day.date">
                  <th scope="row">{{ day.date }}</th>
                   <template v-if="isCovered(day.date)"><td>{{ count(day.calls) }}</td><td v-for="key in shownCapabilities" :key="key">{{ count(capabilityCount(day, key)) }}</td></template>
                   <td v-else :colspan="1 + shownCapabilities.length">— 尚未覆盖</td>
                </tr></tbody>
              </table>
          </div>
        </div>
        <footer v-if="incompleteActivity" class="muted analysis-note">调用数据不完整，缺失不记为零。</footer>
      </section>

      <section class="ops-block" aria-labelledby="ops-ranking">
        <header class="section-heading">
          <div><h3 id="ops-ranking">模型排行</h3><p class="muted">所选范围 · 按调用量前 10</p></div>
        </header>
         <div class="analysis-controls" data-workspace-reveal="content">
         <a-segmented v-model:value="rankingView" :options="panelViews" aria-label="模型排行展示方式" />
        </div>
         <div :key="rankingView" class="analysis-viewport" data-workspace-reveal="content">
          <div v-if="rankingView === 'chart' && rankOption" class="rank-figure">
            <EChart :key="historyChartKey" class="chart-stage" :option="rankOption" label="按调用量排行，数值见明细" height="fill" />
            <ol class="rank-key" aria-label="排名前五的模型">
              <li v-for="(model, index) in ranking.slice(0, 5)" :key="`${model.offering_id || model.model_id}:${model.capability}`">
                <span class="rank-dot" :style="{ backgroundImage: rankSwatch(index) }" aria-hidden="true" />
                <span class="model-identity" :title="model.model_name || model.model_id">
                  <ModelIcon :model-id="model.model_id || model.model_name" size="small" />
                  <span class="model-ellipsis">{{ model.model_name || model.model_id }}</span>
                </span>
                <strong>{{ count(model.calls) }}</strong>
              </li>
            </ol>
          </div>
          <div v-else-if="rankingView === 'list' && ranking.length" class="chart-scroll" data-local-table-scroll tabindex="0" role="region" aria-label="模型排行明细">
              <table>
                 <thead><tr><th scope="col">名次</th><th scope="col">模型</th><th scope="col">分类</th><th scope="col">调用量（次）</th></tr></thead>
                <tbody><tr v-for="(model, index) in ranking" :key="`${model.offering_id || model.model_id}:${model.capability}`">
                  <td>{{ count(index + 1) }}</td>
                  <th scope="row" :title="model.model_id">
                    <span class="model-identity"><ModelIcon :model-id="model.model_id || model.model_name" size="small" /><span>{{ model.model_name || model.model_id }}</span></span>
                  </th>
                  <td>{{ capabilityName(model.capability) || '—' }}</td>
                   <td>{{ count(model.calls) }}</td>
                </tr></tbody>
              </table>
          </div>
           <p v-else class="empty-copy">{{ !coveredTrend.length ? '— 暂无可展示的历史数据' : '该范围内暂无调用量排行。' }}</p>
        </div>
        <footer v-if="rankOption" class="muted analysis-note">图形占比仅按榜内调用量计算。</footer>
      </section>
    </div>

    <section class="ops-block" aria-labelledby="ops-finance">
      <header class="section-heading">
        <div><h3 id="ops-finance">消耗与利润</h3><p class="muted">利润仅统计能核对用量、退款和上游成本的任务；未知成本不按零计。</p></div>
        <a-segmented v-model:value="financeView" :options="panelViews" aria-label="消耗与利润展示方式" />
      </header>
      <div :key="financeView" class="analysis-viewport" data-workspace-reveal="content">
      <div v-if="financeView === 'chart'" class="finance-charts">
        <div>
          <h4>积分收支</h4>
          <EChart v-if="pointsOption" :key="historyChartKey" class="chart-stage" :option="pointsOption" label="用户实扣、退款及净额积分，数值见明细" />
          <p v-else class="empty-copy">— 暂无可展示的积分明细</p>
        </div>
        <div>
          <h4>利润与覆盖率（元 / %）</h4>
          <EChart v-if="dollarsOption" :key="historyChartKey" class="chart-stage" :option="dollarsOption" label="可比对积分折值、上游净成本、利润及覆盖率，数值见明细" />
          <p v-else class="empty-copy">— 暂无可展示的利润或覆盖率</p>
        </div>
      </div>
      <div v-else-if="coveredTrend.length" class="chart-scroll" data-local-table-scroll tabindex="0" role="region" aria-label="每日积分与利润明细">
          <table>
            <thead><tr><th scope="col">日期</th><th scope="col">实扣（积分）</th><th scope="col">退款（积分）</th><th scope="col">净额（积分）</th><th scope="col">折值（元）</th><th scope="col">净成本（元）</th><th scope="col">利润（元）</th><th scope="col">覆盖率</th></tr></thead>
            <tbody><tr v-for="day in coveredTrend" :key="day.date"><th scope="row">{{ day.date }}</th><td>{{ decimal(day.charged_points) }}</td><td>{{ decimal(day.refunded_points) }}</td><td>{{ decimal(day.net_points) }}</td><td>{{ decimal(day.matched_points_usd) }}</td><td>{{ decimal(day.matched_upstream_usd) }}</td><td>{{ decimal(day.verified_difference_usd) }}</td><td>{{ ratioPercent(day.coverage_ratio) }}</td></tr></tbody>
          </table>
      </div>
      <p v-else class="empty-copy">— 暂无可展示的每日积分与利润明细</p>
      </div>
      <p v-if="incompletePoints" class="muted footnote">历史服务尚未提供完整的实扣和退款数据。</p>
    </section>

    </section>

    <section class="ops-block" aria-labelledby="ops-links">
      <h2 id="ops-links">业务入口</h2>
      <div class="links-grid" data-workspace-reveal="content">
        <button v-for="link in links" :key="link.tab" type="button" @click="state.chooseTab(link.tab)">
          <strong>{{ link.label }} <span aria-hidden="true">→</span></strong><span>{{ link.note }}</span>
        </button>
      </div>
    </section>
  </div>
</template>

<style scoped>
.ops-dashboard {
  display: grid;
  gap: 16px;
  --pro-chart-cyan: #087d9c;
  --pro-chart-cyan-depth: #2457c7;
  --pro-chart-blue: #275cbe;
  --pro-chart-blue-depth: #213c9f;
  --pro-chart-violet: #814ac2;
  --pro-chart-violet-depth: #5937a3;
  --pro-chart-amber: #a35b1a;
  --pro-chart-amber-depth: #854319;
  --pro-chart-grid: #627daa40;
  --pro-chart-hover: #406bc312;
  --pro-chart-halo: #466cf52a;
  --pro-chart-wash: #4378e845;
  --pro-chart-clear: #4378e800;
}
:global(:root[data-theme='dark']) .ops-dashboard {
  --pro-chart-cyan: #59e2fc;
  --pro-chart-cyan-depth: #3567ef;
  --pro-chart-blue: #9ab8ff;
  --pro-chart-blue-depth: #5368f3;
  --pro-chart-violet: #c4a0ff;
  --pro-chart-violet-depth: #7346db;
  --pro-chart-amber: #ffcb81;
  --pro-chart-amber-depth: #ce7137;
  --pro-chart-grid: #91b6fa33;
  --pro-chart-hover: #7c9dff17;
  --pro-chart-halo: #5482ff54;
  --pro-chart-wash: #467cff59;
  --pro-chart-clear: #467cff00;
}
.chart-stage { background: transparent; }
.ops-heading, .section-heading { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; flex-wrap: wrap; }
.ops-heading h1 { font-size: clamp(24px, 3vw, 33px); margin: 4px 0; }
.ops-heading p, .section-heading p { margin: 3px 0 0; }
.ops-group { display: grid; min-width: 0; gap: 14px; }
.group-heading { align-items: center; padding: 8px 0 2px; }
.group-heading h2 { margin: 0; color: var(--pro-text); font-size: 21px; }
.live-clock { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 12px; color: var(--pro-primary); font-size: 12px; font-variant-numeric: tabular-nums; }
.ops-block { min-width: 0; padding: 18px; border: 1px solid var(--pro-line); border-radius: 14px; background: var(--pro-surface); }
.ops-block h2, .ops-block h3 { margin: 0; color: var(--pro-text); font-size: 17px; line-height: 1.35; }
.muted { color: var(--pro-muted); }
.stat-grid, .live-grid, .analysis-grid, .finance-charts, .links-grid { display: grid; gap: 12px; }
.stat-grid { margin-top: 14px; grid-template-columns: repeat(4, minmax(0, 1fr)); }
.stat-tile { --material-inset-accent: var(--pro-accent-line); display: flex; flex-direction: column; gap: 6px; min-width: 0; padding: 13px 14px; border: 1px solid var(--pro-line); border-block-start: 3px solid var(--material-inset-accent); border-radius: 10px; background: var(--material-inset-fill, var(--pro-subtle)); }
.stat-tile.points { --material-inset-accent: var(--pro-good); }
.stat-tile.cost { --material-inset-accent: var(--pro-warning-text); }
.stat-tile.margin { --material-inset-accent: var(--pro-primary); --material-inset-fill: var(--pro-tint); }
.stat-tile h4, .stat-tile p { margin: 0; }
.stat-tile h4 { color: var(--pro-text); font-size: 13px; }
.stat-tile .stat-value { color: var(--pro-text); font-size: clamp(21px, 2.2vw, 31px); line-height: 1.2; font-weight: 700; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.stat-value small { font-size: 11px; font-weight: 500; color: var(--pro-muted); }
.stat-note { font-size: 12px; color: var(--pro-muted); }
.live-section { container: overview-live / inline-size; }
.live-grid { grid-template-columns: minmax(0, 1fr); align-items: stretch; gap: 12px; }
.live-flow { grid-column: 1 / -1; align-self: start; }
@container overview-live (width < 640px) {
  .live-flow { --flow-compact-max: 350px; }
}
.live-grid > .ops-block { padding: 14px; }
@container overview-live (min-width: 640px) {
  .live-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .live-flow { grid-column: auto; }
}
@container overview-live (min-width: 940px) {
  .live-grid { grid-template-columns: minmax(0, 1.1fr) repeat(2, minmax(0, 1fr)); }
  .live-flow { grid-column: 1 / -1; }
}
.queue-block, .pressure-card { display: flex; flex-direction: column; }
.queue-block { container: overview-queue / inline-size; }
.host-card { display: flex; flex-direction: column; }
.host-card > .host-sample { margin-block-start: auto; padding-block-start: 9px; }
.live-chart-slot { position: relative; flex: 1 0 auto; min-width: 0; margin-top: 6px; }
.live-chart-slot > .chart-stage { position: absolute; inset: 0; }
.queue-chart-slot { min-height: 128px; }
.platform-queue-drilldown { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 12px; width: 100%; margin-block: 8px 2px; padding: 8px; border: 1px solid var(--pro-line); border-radius: 8px; background: var(--pro-subtle); color: var(--pro-text); text-align: start; cursor: pointer; }
.platform-queue-drilldown:focus-visible { outline: 2px solid var(--pro-primary); outline-offset: 2px; }
.platform-queue-drilldown strong { font-variant-numeric: tabular-nums; }
.platform-queue-link { margin-inline-start: auto; color: var(--pro-primary); }
.queue-settlement { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 5px; margin: 6px 0 0; }
.queue-settlement > div { padding: 4px; border-radius: 6px; background: var(--pro-subtle); text-align: center; }
.queue-settlement dt { color: var(--pro-muted); font-size: 11px; }
.queue-settlement dd { margin: 0; font-weight: 650; font-variant-numeric: tabular-nums; }
.queue-timeouts { display: grid; grid-template-columns: minmax(0, 1fr); gap: 8px; margin: 10px 0 0; }
@container overview-queue (min-width: 24rem) {
  .queue-timeouts { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
.queue-timeouts > div { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 6px; padding: 8px; border: 1px solid var(--pro-line); border-radius: 12px; background: var(--pro-subtle); }
.queue-timeouts dt { color: var(--pro-muted); font-size: 11px; }
.queue-timeout-duration { white-space: nowrap; }
.queue-timeouts dd { margin: 0; color: var(--pro-warning-text); font-size: 16px; font-weight: 650; font-variant-numeric: tabular-nums; text-align: end; white-space: nowrap; }
.pressure-chart-slot { min-height: 112px; }
.live-title { display: flex; align-items: center; gap: 6px; }
.live-help { display: inline-grid; place-items: center; flex: none; width: 22px; height: 22px; padding: 0; border: 1px solid var(--pro-line); border-radius: 50%; color: var(--pro-muted); background: var(--pro-subtle); font: inherit; font-size: 12px; font-weight: 600; cursor: help; }
.live-help:hover, .live-help:focus-visible { color: var(--pro-primary); border-color: var(--pro-primary); }
.live-help:focus-visible { outline: 2px solid var(--pro-primary); outline-offset: 2px; }
.pressure-active, .pressure-stats { display: grid; gap: 5px; margin: 8px 0 0; }
.pressure-active { grid-template-columns: repeat(4, minmax(0, 1fr)); }
.pressure-stats { grid-template-columns: repeat(4, minmax(0, 1fr)); margin-top: 6px; }
.pressure-active > div, .pressure-stats > div { min-width: 0; padding: 4px; border-radius: 6px; background: var(--pro-subtle); text-align: center; }
.pressure-active > :first-child { background: var(--pro-tint); }
.pressure-active dt, .pressure-stats dt { color: var(--pro-muted); font-size: 11px; word-break: keep-all; }
.pressure-active dd, .pressure-stats dd { margin: 0; color: var(--pro-text); font-size: 12px; font-weight: 700; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.pressure-stats .pressure-latency { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pressure-active dd { font-size: 17px; }
.pressure-trend { display: flex; justify-content: space-between; gap: 4px 8px; flex-wrap: wrap; align-items: baseline; margin-top: 8px; }
.pressure-trend h4, .pressure-trend p { margin: 0; color: var(--pro-muted); font-size: 12px; }
.pressure-trend strong { color: var(--pro-text); font-variant-numeric: tabular-nums; }
.live-chart-placeholder { position: absolute; inset: 0; display: grid; place-content: center; margin: 0; padding: 8px; text-align: center; font-size: 12px; }
.resource-list { display: grid; gap: 10px; margin: 12px 0 0; }
.resource-metric { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: baseline; gap: 6px 8px; padding: 9px 10px; background: var(--pro-subtle); border-radius: 8px; }
.resource-metric dt { overflow-wrap: anywhere; }
.resource-metric dd { margin: 0; font-variant-numeric: tabular-nums; }
.resource-metric dd:not(.resource-capacity) { text-align: end; font-weight: 700; white-space: nowrap; }
.resource-metric meter, .resource-capacity { grid-column: 1 / -1; }
.resource-metric meter { display: block; width: 100%; height: 10px; accent-color: var(--pro-primary); }
.resource-list meter::-webkit-meter-optimum-value { background: var(--pro-primary); }
.resource-capacity, .sample-meta { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 12px; font-variant-numeric: tabular-nums; }
.resource-capacity { font-size: 12px; }
.resource-capacity > span, .sample-time time { white-space: nowrap; }
.worker-header, .worker-controls, .worker-metadata { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 16px; }
.worker-header { justify-content: space-between; }
.finance-charts h4 { margin: 0; color: var(--pro-text); font-size: 14px; }
.worker-status { margin-block-start: 12px; padding-block: 12px; }
.worker-metadata { margin-top: 7px; gap: 5px 12px; }
.worker-lane-list { display: grid; gap: 10px; margin-block-start: 14px; }
.worker-lane-list > p { margin: 0; }
.worker-lane { min-width: 0; padding-block-end: 8px; border-block-end: 1px solid var(--pro-line); }
.worker-lane h4 { margin: 0; color: var(--pro-text); }
.worker-metadata p, .worker-controls .footnote { margin: 0; }
.worker-last-error { flex: 0 0 100%; padding-inline-start: 8px; border-inline-start: 2px solid var(--pro-warning-line); color: var(--pro-warning-text); font-size: 12px; overflow-wrap: anywhere; }
.worker-error-recovered { border-color: var(--pro-line); color: var(--pro-muted); }
.footnote { margin: 9px 0 0; font-size: 12px; }
.model-identity { display: inline-flex; min-width: 0; align-items: center; gap: 5px; }
.analysis-grid { grid-template-columns: minmax(0, 1.45fr) minmax(0, 1fr); align-items: stretch; }
.analysis-grid > .ops-block { display: flex; flex-direction: column; }
.analysis-controls { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 10px; }
.analysis-controls > :deep(.ant-segmented) { margin-inline-start: auto; }
.analysis-viewport { margin-top: 10px; min-width: 0; }
.chart-scroll { max-height: min(320px, 55vh); overflow: auto; scrollbar-width: thin; }
.analysis-grid .analysis-viewport { block-size: 300px; flex-shrink: 0; }
.analysis-grid .chart-scroll { max-height: 100%; }
.analysis-grid .analysis-note { margin-block-start: auto; padding-block-start: 9px; font-size: 12px; line-height: 1.5; }
.chart-scroll thead th { position: sticky; top: 0; z-index: 1; background: var(--pro-subtle); }
table { border-collapse: separate; border-spacing: 0; width: 100%; text-align: left; }
th, td { border-bottom: 1px solid var(--pro-line); padding: 5px 7px; white-space: nowrap; font-variant-numeric: tabular-nums; }
.rank-figure { display: grid; height: 100%; grid-template-rows: minmax(0, 1fr) auto; gap: 8px; min-width: 0; }
.rank-key { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 150px), 1fr)); gap: 4px 12px; list-style: none; margin: 0; padding: 0; font-size: 12px; }
.rank-key li { display: grid; grid-template-columns: 8px minmax(0, 1fr) auto; gap: 6px; align-items: center; }
.rank-dot { width: 8px; height: 8px; border-radius: 50%; box-shadow: 0 0 6px var(--pro-chart-halo); }
.model-ellipsis, .rank-key strong { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rank-key strong { max-width: 64px; font-variant-numeric: tabular-nums; }
.empty-copy { padding: 14px 0 0; margin-bottom: 0; color: var(--pro-muted); }
.finance-charts { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.finance-charts > div { min-width: 0; padding: 12px; }
.links-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); margin-top: 12px; gap: 8px; }
.links-grid button { padding: 9px 10px; border: 1px solid var(--pro-line); border-radius: 8px; background: var(--pro-subtle); text-align: left; color: var(--pro-primary); cursor: pointer; }
.links-grid button:hover { background: var(--pro-tint); }
.links-grid button > span { display: block; color: var(--pro-muted); font-size: 12px; }
@container overview-live (max-width: 300px) {
  .pressure-active { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@media (max-width: 800px) { .stat-grid, .links-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } .analysis-grid, .finance-charts { grid-template-columns: minmax(0, 1fr); } }
@media (max-width: 580px) { .ops-block { padding: 12px; } .stat-tile { padding: 9px; } }
</style>
