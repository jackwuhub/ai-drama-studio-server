<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { ApiError } from '../../api'
import type { AdminOverview, AdminOverviewRankMetric, AdminOverviewTask, AdminOverviewTaskFilter } from '../../api/types'
import EChart from '../../components/EChart.vue'
import ModelIcon from '../../components/ModelIcon.vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { generationStatusLabel } from '../generations/status'
import { activityChart, businessQueueChart, capabilityCount, capabilityKeys, capabilityName, coveragePercent, decimalCoordinate, dollarsChart, pointsChart, rankChart, rankColor, rankMetrics } from './charts'
import { activeTasks, availableHistory, count, decimal, generationSuccessRate, gib, lastCoveredDay, percent, percentValue, taskSuccessRate, totalCalls, validCount } from './presentation'

const props = defineProps<{ state: WorkspaceState }>()
const options = [1, 7, 30] as const
type Days = typeof options[number]

const days = ref<Days>(7)
const data = shallowRef<AdminOverview | null>(null)
const receivedAt = ref('')
const error = ref('')
const loading = ref(false)
let request: AbortController | undefined
let taskRequest: AbortController | undefined
let timer: number | undefined
let overviewRefreshQueued = false
let tasksRefreshQueued = false

const queue = computed(() => data.value?.queue)
const queueOption = computed(() => businessQueueChart(queue.value))
const queueTotal = computed(() => activeTasks(queue.value))
const queueTiming = computed(() => data.value?.runtime?.queue_timing)
const reservedShare = computed(() => {
  const available = decimalCoordinate(queueTiming.value?.available_points)
  const reserved = decimalCoordinate(queueTiming.value?.reserved_points)
  if (available === null || reserved === null || available < 0 || reserved < 0 || available + reserved === 0) return null
  return reserved / (available + reserved) * 100
})
const worker = computed(() => data.value?.runtime?.worker)
const workerStates = { idle: '空闲', busy: '执行中', stale: '心跳已超时', restarting: '重启中', not_configured: '未启用' }
const workerErrorLabels: Record<string, string> = {
  reconciliation_scan_failed: '读取待对账任务失败',
  submission_timeout_scan_failed: '扫描提交超时任务失败',
  submission_timeout_finalize_failed: '处理提交超时任务失败',
  upstream_scope_unavailable: '上游凭证或服务范围不可用',
  ledger_http_status: '上游账单接口返回异常状态',
  reconciliation_pending: '账单核对暂未完成',
}
const workerActionPending = ref(false)
const workerActionMessage = ref('')
const workerActionError = ref('')
const host = computed(() => data.value?.host)
const hasHostSample = computed(() => percentValue(host.value?.cpu_percent) || percentValue(host.value?.memory_percent) || validCount(host.value?.memory_total_bytes) || validCount(host.value?.memory_used_bytes))
const history = computed(() => availableHistory(data.value))
const trend = computed(() => Array.isArray(history.value?.trend) ? history.value.trend : [])
const cutoffDay = computed(() => lastCoveredDay(history.value?.generated_at))
const isCovered = (date: string) => !!cutoffDay.value && date <= cutoffDay.value
const coveredTrend = computed(() => trend.value.filter(day => isCovered(day.date)))
const calls = computed(() => totalCalls(coveredTrend.value))
const successRate = computed(() => generationSuccessRate(coveredTrend.value))
const activityViews = [{ key: 'calls', label: '分类调用' }, { key: 'users', label: '去重用户' }] as const
const activityView = ref<typeof activityViews[number]['key']>('calls')
const activityOption = computed(() => activityChart(trend.value, isCovered, activityView.value))
const shownCapabilities = computed(() => capabilityKeys(trend.value, isCovered))
const incompleteActivity = computed(() => coveredTrend.value.some(day => !validCount(day.active_users) || !day.calls_by_type))
const rankMetric = ref<AdminOverviewRankMetric>('calls')
const rankSelection = computed(() => rankMetrics.find(metric => metric.key === rankMetric.value)!)
const rankSource = computed(() => history.value?.model_rankings?.[rankMetric.value] ?? (rankMetric.value === 'calls' ? history.value?.models : undefined))
const ranking = computed(() => coveredTrend.value.length && Array.isArray(rankSource.value) ? rankSource.value.slice(0, 10) : [])
const rankOption = computed(() => rankChart(ranking.value, rankMetric.value))
const signedRank = computed(() => rankMetric.value === 'net_points' && ranking.value.some(model => /^-[0-9.]+$/.test(model.net_points ?? '') && Number(model.net_points) < 0))
const stability = computed(() => data.value?.runtime?.model_stability)
const modelFailures = computed(() => stability.value?.models ?? [])
const maxFailures = computed(() => Math.max(1, ...modelFailures.value.map(item => item.failed)))
function inspectFailures(modelId: string) {
  if (stability.value) props.state.openModelFailureTasks(modelId, stability.value.from, stability.value.to)
}
const finance = computed(() => coveredTrend.value.length ? history.value?.finance : undefined)
const pointsOption = computed(() => pointsChart(trend.value, isCovered))
const dollarsOption = computed(() => dollarsChart(trend.value, isCovered))
const incompletePoints = computed(() => coveredTrend.value.some(day => day.charged_points == null || day.refunded_points == null))
const taskFilters = [{ key: 'all', label: '全部' }, { key: 'failed', label: '失败' }, { key: 'settlement_pending', label: '待结算' }, { key: 'submit_unknown', label: '提交待核对' }] as const
const taskFilter = ref<AdminOverviewTaskFilter>('all')
const tasks = shallowRef<AdminOverviewTask[] | null>(null)
const tasksLoading = ref(false)
const tasksError = ref('')
const settlementLabels = { pending: '待结算', awaiting_bill: '结果已返回·待核账', response_incomplete: '响应不完整·待核对', charged: '已扣积分', not_charged: '未扣积分', unknown: '未知' }
const taskStatus = (task: AdminOverviewTask) => task.settlement_status === 'awaiting_bill' ? '结果已返回·待核账'
  : task.settlement_status === 'response_incomplete' ? '响应不完整·待核对上游记录'
    : task.status === 'submit_unknown' ? '提交待确认' : generationStatusLabel(task.status) || '—'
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

const shanghaiTime = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
  hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
})
function time(value?: string | null) {
  if (!value) return '—'
  const date = new Date(value)
  return Number.isFinite(date.getTime()) ? shanghaiTime.format(date) : '—'
}
function seconds(value?: number | null) {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? `${value.toLocaleString('zh-CN', { maximumFractionDigits: 1 })} 秒` : '—'
}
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
  if (data.value?.stats?.generated_at === null) return '尚无成功聚合，等待服务端写入首批统计后显示。'
  if (props.state.mockMode) return '开发模拟模式不提供真实统计和服务器采样。'
  return loading.value && !error.value ? '' : '历史统计暂不可用。'
})

async function load() {
  if (request) return
  const controller = new AbortController()
  const requestedDays = days.value
  request = controller
  loading.value = true
  const deadline = window.setTimeout(() => controller.abort(), 12_000)
  try {
    const response = await props.state.api.adminOverview(requestedDays, controller.signal)
    if (request !== controller) return
    if (!response || typeof response !== 'object' || !('stats' in response) || !('host' in response) || !('queue' in response)) {
      throw new Error('服务器返回了无效的运营总览数据')
    }
    data.value = response
    receivedAt.value = new Date().toISOString()
    error.value = ''
  } catch (cause) {
    if (request !== controller) return
    error.value = controller.signal.aborted ? '读取总览超时，请稍后重试。' : cause instanceof Error ? cause.message : '无法加载运营总览。'
    if (cause instanceof ApiError && cause.status === 401) {
      data.value = null
      receivedAt.value = ''
      await props.state.refreshProfile()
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
async function loadTasks() {
  if (taskRequest || props.state.mockMode) return
  const controller = new AbortController()
  taskRequest = controller
  tasksLoading.value = true
  const deadline = window.setTimeout(() => controller.abort(), 12_000)
  try {
    const response = await props.state.api.adminOverviewRecentTasks(taskFilter.value, controller.signal)
    if (taskRequest !== controller) return
    if (!Array.isArray(response?.items)) throw new Error('服务器返回了无效的最近任务数据。')
    tasks.value = response.items
    tasksError.value = ''
  } catch (cause) {
    if (taskRequest !== controller) return
    tasksError.value = controller.signal.aborted ? '读取最近任务超时。'
      : cause instanceof ApiError && cause.status === 404 ? '当前服务尚未提供最近任务数据。' : '暂时无法读取最近任务。'
    if (cause instanceof ApiError && cause.status === 401) tasks.value = null
  } finally {
    window.clearTimeout(deadline)
    if (taskRequest === controller) {
      taskRequest = undefined
      tasksLoading.value = false
      if (tasksRefreshQueued) {
        tasksRefreshQueued = false
        void loadTasks()
      }
    }
  }
}
function chooseTaskFilter(next: AdminOverviewTaskFilter) {
  if (taskFilter.value === next) return
  taskRequest?.abort()
  taskRequest = undefined
  taskFilter.value = next
  tasks.value = null
  tasksError.value = ''
  void loadTasks()
}
function refresh() {
  void load()
  void loadTasks()
}
function refreshAfterWorkerAction() {
  if (request) overviewRefreshQueued = true
  else void load()
  if (taskRequest) tasksRefreshQueued = true
  else void loadTasks()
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
  request?.abort()
  request = undefined
  days.value = next
  data.value = null
  receivedAt.value = ''
  error.value = ''
  void load()
}
function refreshVisible() {
  if (document.visibilityState === 'visible') refresh()
}
onMounted(() => {
  refreshVisible()
  timer = window.setInterval(refreshVisible, 5_000)
  document.addEventListener('visibilitychange', refreshVisible)
})
onBeforeUnmount(() => {
  request?.abort()
  request = undefined
  taskRequest?.abort()
  taskRequest = undefined
  window.clearInterval(timer)
  document.removeEventListener('visibilitychange', refreshVisible)
})
</script>

<template>
  <div class="ops-dashboard">
    <header class="ops-heading">
      <div>
        <div class="page-eyebrow">OPERATIONS / 工作空间</div>
        <h1>运营总览</h1>
        <p class="muted">查看实时任务队列与 API 节点资源，按日追踪模型调用及已核实的消耗差额。</p>
      </div>
      <a-space wrap>
        <a-button type="primary" @click="state.chooseTab('生成任务')">查看全部任务</a-button>
      </a-space>
    </header>

    <a-alert v-if="error" type="error" show-icon message="本次读取失败"
      :description="receivedAt ? `${error} 当前显示上次成功读取的数据，不是最新状态。` : error" />

    <section class="ops-block" aria-labelledby="ops-kpis">
      <header class="section-heading">
        <div>
          <h2 id="ops-kpis">核心指标</h2>
          <p class="muted">每 30 分钟聚合入库 · 最近成功批次截至 {{ time(history?.generated_at) }} · 上海时间（UTC+8）</p>
        </div>
        <a-space wrap role="group" aria-label="历史统计日期范围">
          <a-button v-for="option in options" :key="option" :type="days === option ? 'primary' : 'default'"
            :aria-pressed="days === option" @click="chooseDays(option)">{{ option === 1 ? '今日' : `近 ${option} 天` }}</a-button>
        </a-space>
      </header>
      <p v-if="historyMessage" class="muted" role="status">{{ historyMessage }}</p>
      <div class="stat-grid">
        <article v-for="metric in metrics" :key="metric.label" class="stat-tile" :class="metric.tone">
          <h3>{{ metric.label }}</h3>
          <p class="stat-value">{{ metric.value }} <small v-if="metric.value !== '—'">{{ metric.unit }}</small></p>
          <p class="stat-note">{{ metric.note }}</p>
        </article>
      </div>
    </section>

    <div class="live-grid">
      <section class="ops-block queue-block" aria-labelledby="ops-queue">
        <header class="section-heading">
          <div>
            <h2 id="ops-queue">实时业务队列</h2>
          </div>
          <a-tag :color="queue && !error ? 'processing' : 'default'">{{ error && queue ? '上次读取' : queue ? '实时快照' : '无快照' }}</a-tag>
        </header>
        <template v-if="queue">
          <EChart v-if="queueOption" :option="queueOption" label="实时业务队列：各状态任务数，可悬浮查看" :height="164" />
          <p class="muted footnote" v-else>实时队列暂无有效状态数值。</p>
          <div class="queue-summary" aria-label="实时队列数字摘要">
            <div class="queue-summary-item">
              <small>未结束任务</small>
              <strong>{{ count(queueTotal) }}</strong>
            </div>
            <div class="queue-summary-item">
              <small>排队中</small>
              <strong>{{ count(queue.queued) }}</strong>
            </div>
            <div class="queue-summary-item">
              <small>处理中</small>
              <strong>{{ count(queue.running) }}</strong>
            </div>
            <div class="queue-summary-item queue-summary-warning">
              <small>提交超时（15 分钟）</small>
              <strong>{{ count(queue.submit_unknown_stale) }}</strong>
            </div>
            <div class="queue-summary-item queue-summary-warning">
              <small>结算超时（30 分钟）</small>
              <strong>{{ count(queue.settlement_pending_stale) }}</strong>
            </div>
          </div>
        </template>
         <p class="muted footnote" v-else>{{ loading && !data ? '正在读取队列…' : '实时队列暂不可用。' }}</p>
         <p v-if="queueTiming" class="muted footnote">
           当前可用 {{ decimal(queueTiming.available_points) }} 积分 · 当前预占 {{ decimal(queueTiming.reserved_points) }} 积分（{{ count(queueTiming.reserved_jobs) }} 项任务）· 已有结果待核账 {{ count(queueTiming.observed_pending) }} 笔
         </p>
         <div v-if="reservedShare !== null" class="wallet-reservation-meter" role="img" :aria-label="`钱包总额中预占 ${reservedShare.toLocaleString('zh-CN', { maximumFractionDigits: 2 })}%`" title="显示全站钱包总额中当前真实预占占比，不代表任务生成百分比">
           <span class="wallet-reservation-available" />
           <span v-if="reservedShare > 0" class="wallet-reservation-held" :style="{ width: `${Math.max(reservedShare, 0.25)}%` }" />
         </div>
         <p v-if="reservedShare !== null" class="muted footnote">预占占钱包总额 {{ reservedShare.toLocaleString('zh-CN', { maximumFractionDigits: 2 }) }}% · 仅表示真实积分预占，不是任务进度。</p>
      </section>

      <section class="ops-block" aria-labelledby="ops-host">
        <header class="section-heading">
          <div>
            <h2 id="ops-host">服务器资源</h2>
            <p class="muted">当前 API 节点，不代表集群资源</p>
          </div>
        </header>
        <dl class="resource-list">
          <div>
            <dt>CPU 使用率</dt><dd>{{ percent(host?.cpu_percent) }}</dd>
            <meter v-if="percentValue(host?.cpu_percent)" min="0" max="100" :value="host.cpu_percent" aria-label="CPU 使用率" />
          </div>
          <div>
            <dt>内存使用率</dt><dd>{{ percent(host?.memory_percent) }}</dd>
            <meter v-if="percentValue(host?.memory_percent)" min="0" max="100" :value="host.memory_percent" aria-label="内存使用率" />
            <p class="muted footnote">已用 {{ gib(host?.memory_used_bytes) }} / 总量 {{ gib(host?.memory_total_bytes) }}</p>
          </div>
        </dl>
        <p class="muted footnote">{{ hasHostSample && host?.sampled_at ? `采样于 ${time(host.sampled_at)}（上海时间）` : '暂无有效采样时间' }}<template v-if="!percentValue(host?.cpu_percent) || !percentValue(host?.memory_percent)"> · 缺失指标显示为 —</template></p>
        <div class="worker-status">
          <h3>本 API 节点对账 Worker</h3>
          <div class="worker-controls"><a-space wrap>
              <a-button size="small" :loading="workerActionPending" :disabled="!worker?.control_available || worker?.restarting" @click="controlWorker('run')">立即执行</a-button>
              <a-popconfirm title="确认重启本 API 节点的对账 Worker？" description="当前处理中任务会先收到取消信号，等待任务退出后再启动 Worker。" ok-text="确认重启" cancel-text="取消" @confirm="controlWorker('restart')">
                <a-button size="small" :loading="workerActionPending || worker?.restarting" :disabled="!worker?.control_available">重启 Worker</a-button>
              </a-popconfirm>
            </a-space><span v-if="!worker?.control_available" class="muted footnote">当前实例未启用可控 Worker。</span>
          </div>
          <p><a-tag :color="worker?.state === 'stale' ? 'orange' : worker?.state === 'busy' ? 'processing' : 'default'">{{ worker ? workerStates[worker.state] ?? '状态未知' : '暂无观测' }}</a-tag>
            <template v-if="worker?.state === 'idle' || worker?.state === 'busy'">活跃对账循环 {{ count(worker.active) }} 个</template>
          </p>
          <p class="muted footnote">最近心跳：{{ time(worker?.heartbeat_at) }} · 不统计上游或其他节点的执行器。</p>
          <p v-if="worker?.last_error" class="worker-last-error" role="status"><strong>最近错误：</strong>{{ workerErrorLabels[worker.last_error.code] ?? 'Worker 执行异常' }} · {{ time(worker.last_error.occurred_at) }}</p>
          <p v-else class="muted footnote">最近错误：暂无记录</p>
          <p v-if="workerActionMessage" class="muted footnote" role="status">{{ workerActionMessage }}，稍后刷新状态确认。</p>
          <p v-if="workerActionError" class="worker-last-error" role="alert">{{ workerActionError }}</p>
        </div>
      </section>

      <section class="ops-block" aria-labelledby="ops-stability">
        <header class="section-heading"><div><h2 id="ops-stability">模型稳定性</h2><p class="muted">近 24 小时 · 失败任务前 5</p></div></header>
        <ol v-if="modelFailures.length" class="stability-list">
          <li v-for="model in modelFailures" :key="model.model_id">
            <button type="button" :title="model.model_name || model.model_id" :aria-label="`查看 ${model.model_name || model.model_id} 的失败任务`" @click="inspectFailures(model.model_id)">
              <span class="model-identity">
                <ModelIcon :model-id="model.model_id" size="small" />
                <span class="model-ellipsis">{{ model.model_name || model.model_id }}</span>
              </span>
              <strong>{{ count(model.failed) }} / {{ count(model.finished) }}</strong>
              <span class="stability-track" aria-hidden="true"><span :style="{ width: `${100 * model.failed / maxFailures}%` }" /></span>
              <small>成功率 {{ percent(taskSuccessRate(model.finished - model.failed, model.failed)) }}</small>
            </button>
          </li>
        </ol>
        <p v-else class="empty-copy">{{ !stability ? '稳定性数据暂不可用' : stability.finished === 0 ? '近 24 小时暂无已结束任务' : `近 24 小时无失败 · ${count(stability.finished)} 项已结束任务` }}</p>
        <p v-if="modelFailures.length" class="muted footnote">按任务创建时间统计 · 失败数 / 已结束数 · 点击查看。</p>
      </section>
    </div>

    <div class="analysis-grid">
      <section class="ops-block" aria-labelledby="ops-trend">
        <header class="section-heading">
          <div><h2 id="ops-trend">每日使用趋势</h2><p class="muted">按上海日历日统计 · 仅统计截至最近成功批次的数据</p></div>
          <div class="trend-kpi"><strong>{{ percent(successRate) }}</strong> 生成成功率 <p class="muted">成功 ÷（成功 + 失败）</p></div>
        </header>
        <a-space wrap class="rank-controls" role="group" aria-label="每日使用趋势指标">
          <a-button v-for="view in activityViews" :key="view.key" size="small" :type="activityView === view.key ? 'primary' : 'default'"
            :aria-pressed="activityView === view.key" @click="activityView = view.key">{{ view.label }}</a-button>
        </a-space>
        <template v-if="trend.length">
          <EChart v-if="activityOption" :option="activityOption" :label="activityView === 'users' ? '每日去重用户趋势，精确数值见下方明细' : '每日分类调用堆叠图与调用总量，精确数值见下方明细'" :height="300" />
          <p v-else class="empty-copy">{{ activityView === 'users' && coveredTrend.length ? '— 暂无可用的去重用户统计。' : '— 暂无可展示的历史数据' }}</p>
          <p class="muted footnote">去重用户按当天实际调用上游的用户统计，不跨天相加。<template v-if="incompleteActivity"> 分类调用或去重用户尚未由服务端完整提供，缺失不记为零。</template></p>
          <details class="trend-detail">
            <summary>查看每日明细</summary>
            <div class="chart-scroll" tabindex="0" role="region" aria-label="每日调用统计明细">
              <table>
                <thead><tr><th scope="col">日期</th><th scope="col">调用</th><th scope="col">去重用户</th><th v-for="key in shownCapabilities" :key="key" scope="col">{{ capabilityName(key) }}调用</th><th scope="col">任务</th><th scope="col">完成</th><th scope="col">失败</th></tr></thead>
                <tbody><tr v-for="day in trend" :key="day.date">
                  <th scope="row">{{ day.date }}</th>
                  <template v-if="isCovered(day.date)"><td>{{ count(day.calls) }}</td><td>{{ count(day.active_users) }}</td><td v-for="key in shownCapabilities" :key="key">{{ count(capabilityCount(day, key)) }}</td><td>{{ count(day.jobs) }}</td><td>{{ count(day.succeeded) }}</td><td>{{ count(day.failed) }}</td></template>
                  <td v-else :colspan="5 + shownCapabilities.length">— 尚未覆盖</td>
                </tr></tbody>
              </table>
            </div>
          </details>
        </template>
        <p v-else class="empty-copy">{{ history ? '该范围内没有每日明细。' : '— 暂无可展示的历史数据' }}</p>
      </section>

      <section class="ops-block" aria-labelledby="ops-ranking">
        <header class="section-heading">
          <div><h2 id="ops-ranking">模型排行</h2><p class="muted">所选范围 · 按{{ rankSelection.label }}前 10</p></div>
        </header>
        <a-space wrap class="rank-controls" role="group" aria-label="模型排行指标">
          <a-button v-for="metric in rankMetrics" :key="metric.key" size="small" :type="rankMetric === metric.key ? 'primary' : 'default'"
            :aria-pressed="rankMetric === metric.key" @click="rankMetric = metric.key">{{ metric.label }}</a-button>
        </a-space>
        <template v-if="rankOption">
          <div class="rank-figure">
            <EChart :option="rankOption" :label="`按${rankSelection.label}排行，精确数值见明细`" :height="signedRank ? Math.max(172, ranking.length * 20 + 36) : 186" />
            <ol class="rank-key" aria-label="排名前五的模型">
              <li v-for="(model, index) in ranking.slice(0, 5)" :key="`${model.model_id}:${model.capability}`">
                <span class="rank-dot" :style="{ backgroundColor: rankColor(index) }" aria-hidden="true" />
                <span class="model-identity" :title="model.model_name || model.model_id">
                  <ModelIcon :model-id="model.model_id" size="small" />
                  <span class="model-ellipsis">{{ model.model_name || model.model_id }}</span>
                </span>
                <strong>{{ rankMetric === 'net_points' ? decimal(model.net_points) : count(model[rankMetric]) }}</strong>
              </li>
            </ol>
          </div>
          <p class="muted footnote">{{ signedRank ? '净消耗含负数，改用带正负轴的条形图。' : '占比仅按榜内正值计算。' }}</p>
          <details class="trend-detail">
            <summary>查看排行明细</summary>
            <div class="chart-scroll" tabindex="0" role="region" aria-label="模型排行明细">
              <table>
                <thead><tr><th scope="col">名次</th><th scope="col">模型</th><th scope="col">分类</th><th scope="col">{{ rankSelection.label }}（{{ rankSelection.unit }}）</th><th scope="col">任务样本</th><th scope="col">成功</th><th v-if="rankMetric !== 'failed'" scope="col">失败</th><th scope="col">成功率</th></tr></thead>
                <tbody><tr v-for="(model, index) in ranking" :key="`${model.model_id}:${model.capability}`">
                  <td>{{ index + 1 }}</td>
                  <th scope="row" :title="model.model_id">
                    <span class="model-identity"><ModelIcon :model-id="model.model_id" size="small" /><span>{{ model.model_name || model.model_id }}</span></span>
                  </th>
                  <td>{{ capabilityName(model.capability) || '—' }}</td>
                  <td>{{ rankMetric === 'net_points' ? decimal(model.net_points) : count(model[rankMetric]) }}</td><td>{{ count(model.jobs) }}</td><td>{{ count(model.succeeded) }}</td><td v-if="rankMetric !== 'failed'">{{ count(model.failed) }}</td><td>{{ percent(taskSuccessRate(model.succeeded, model.failed)) }}</td>
                </tr></tbody>
              </table>
            </div>
            <p class="muted footnote">成功率 = 成功 ÷（成功 + 失败）；任务样本与调用量口径不同。</p>
          </details>
        </template>
        <p v-else class="empty-copy">{{ !coveredTrend.length ? '— 暂无可展示的历史数据' : !Array.isArray(rankSource) ? '— 服务端尚未提供此排行指标。' : '该范围内暂无可绘制的数值。' }}</p>
      </section>
    </div>

    <section class="ops-block" aria-labelledby="ops-finance">
      <header class="section-heading">
        <div><h2 id="ops-finance">消耗与利润</h2><p class="muted">利润仅统计能核对用量、退款和上游成本的任务；未知成本不按零计。</p></div>
      </header>
      <div class="finance-charts">
        <div>
          <h3>积分收支</h3>
          <EChart v-if="pointsOption" :option="pointsOption" label="用户实扣、退款及净额积分，精确数值见明细" />
          <p v-else class="empty-copy">— 暂无可展示的积分明细</p>
          <p v-if="incompletePoints" class="muted footnote">历史服务尚未提供完整的实扣和退款数据。</p>
        </div>
        <div>
          <h3>利润与覆盖率（元 / %）</h3>
          <EChart v-if="dollarsOption" :option="dollarsOption" label="可比对积分折值、上游净成本、利润及覆盖率，精确数值见明细" />
          <p v-else class="empty-copy">— 暂无可展示的利润或覆盖率</p>
        </div>
      </div>
      <details v-if="coveredTrend.length" class="trend-detail">
        <summary>查看每日积分与利润明细</summary>
        <div class="chart-scroll" tabindex="0" role="region" aria-label="每日积分与利润明细">
          <table>
            <thead><tr><th scope="col">日期</th><th scope="col">实扣（积分）</th><th scope="col">退款（积分）</th><th scope="col">净额（积分）</th><th scope="col">折值（元）</th><th scope="col">净成本（元）</th><th scope="col">利润（元）</th><th scope="col">覆盖率</th></tr></thead>
            <tbody><tr v-for="day in coveredTrend" :key="day.date"><th scope="row">{{ day.date }}</th><td>{{ decimal(day.charged_points) }}</td><td>{{ decimal(day.refunded_points) }}</td><td>{{ decimal(day.net_points) }}</td><td>{{ decimal(day.matched_points_usd) }}</td><td>{{ decimal(day.matched_upstream_usd) }}</td><td>{{ decimal(day.verified_difference_usd) }}</td><td>{{ percent(coveragePercent(day.coverage_ratio)) }}</td></tr></tbody>
          </table>
        </div>
      </details>
      <dl class="finance-grid">
        <div><dt>可比对任务</dt><dd>{{ count(finance?.matched_jobs) }} <small>项</small></dd></div>
        <div><dt>未纳入利润统计</dt><dd>{{ count(finance?.unknown_jobs) }} <small>项</small></dd></div>
        <div><dt>利润统计覆盖率</dt><dd>{{ percent(coveragePercent(finance?.coverage_ratio)) }}</dd></div>
        <div><dt>可比对用户净消耗</dt><dd>{{ decimal(finance?.matched_net_points) }} <small>积分</small></dd></div>
        <div><dt>未纳入利润统计的用户净消耗</dt><dd>{{ decimal(finance?.unknown_net_points) }} <small>积分</small></dd></div>
        <div><dt>可比对积分折值</dt><dd>{{ decimal(finance?.matched_points_usd) }} <small>元</small></dd></div>
      </dl>
      <p class="muted footnote">利润 = 用户净消耗积分（1 积分 = 1 元）− 上游净成本，不含其他运营成本。按任务创建日统计，后续结算和退款会更新历史；覆盖率为可比对任务占纳入核对范围任务的比例。</p>
    </section>

    <section class="ops-block" aria-labelledby="ops-recent">
      <header class="section-heading">
        <div><h2 id="ops-recent">最近任务</h2><p class="muted">按创建时间从新到旧，最多 10 条，不受历史日期范围限制。</p></div>
        <a-space wrap role="group" aria-label="最近任务筛选">
          <a-button v-for="filter in taskFilters" :key="filter.key" size="small" :type="taskFilter === filter.key ? 'primary' : 'default'" :aria-pressed="taskFilter === filter.key"
            @click="chooseTaskFilter(filter.key)">{{ filter.label }}</a-button>
        </a-space>
      </header>
      <p v-if="tasksError" class="muted footnote" role="status">{{ tasksError }}<template v-if="tasks"> {{ tasks.length ? '下方仍显示上次读取的记录。' : '上次读取未返回记录；当前结果未知。' }}</template>
        <a-button size="small" type="link" :loading="tasksLoading" @click="loadTasks">重试</a-button>
      </p>
      <p v-if="!tasks && tasksLoading" class="empty-copy" role="status">正在读取最近任务…</p>
      <p v-else-if="state.mockMode" class="empty-copy">开发模拟模式不提供真实任务快照。</p>
      <p v-else-if="tasks?.length === 0 && !tasksError" class="empty-copy">没有符合当前筛选的最近任务。</p>
      <div v-if="tasks?.length" class="chart-scroll recent-table" tabindex="0" role="region" aria-label="最近任务列表" :aria-busy="tasksLoading">
        <table>
          <thead><tr><th scope="col">模型 / 任务</th><th scope="col">分类</th><th scope="col">业务状态</th><th scope="col">结算状态</th><th scope="col">创建 / 提交 / 完成（上海时间）</th><th scope="col">耗时</th><th scope="col">当前预占（积分）</th><th scope="col">曾预占（积分）</th><th scope="col">实扣（积分）</th></tr></thead>
          <tbody><tr v-for="task in tasks" :key="task.id">
            <th scope="row" :title="task.model_id">
              <span class="model-identity">
                <ModelIcon v-if="task.model_id" :model-id="task.model_id" size="small" />
                <span>{{ task.model_name || task.model_id || '—' }}</span>
              </span>
              <small class="task-id" :title="task.id">{{ task.id }}</small>
            </th>
            <td>{{ capabilityName(task.capability) || '—' }}</td><td>{{ taskStatus(task) }}<small v-if="task.status === 'submit_unknown' && task.settlement_status === 'response_incomplete'" class="task-time">已有上游请求编号，但没有完整结果；不自动扣费，请人工核对上游调用记录。</small><small v-else-if="task.status === 'submit_unknown' && task.settlement_status !== 'awaiting_bill'" class="task-time">尚未确认完整响应，正在核对上游记录。</small></td><td>{{ settlementLabels[task.settlement_status] ?? '—' }}</td>
            <td><span class="task-time">创建 {{ time(task.created_at) }}</span><span class="task-time">提交 {{ time(task.submitted_at) }}</span><span class="task-time">完成 {{ time(task.completed_at) }}</span></td>
            <td>{{ seconds(task.elapsed_seconds) }}</td><td>{{ decimal(task.reserved_points) }}</td><td>{{ decimal(task.prepaid_points) }}</td><td>{{ decimal(task.charged_points) }}</td>
          </tr></tbody>
        </table>
      </div>
    </section>

    <section class="ops-block" aria-labelledby="ops-links">
      <h2 id="ops-links">业务入口</h2>
      <div class="links-grid">
        <button v-for="link in links" :key="link.tab" type="button" @click="state.chooseTab(link.tab)">
          <strong>{{ link.label }} <span aria-hidden="true">→</span></strong><span>{{ link.note }}</span>
        </button>
      </div>
    </section>
  </div>
</template>

<style scoped>
.ops-dashboard { display: grid; gap: 16px; }
.ops-heading, .section-heading { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; flex-wrap: wrap; }
.ops-heading h1 { font-size: clamp(24px, 3vw, 33px); margin: 4px 0; }
.ops-heading p, .section-heading p { margin: 3px 0 0; }
.ops-heading > :last-child { align-self: center; }
.ops-block { min-width: 0; padding: 18px; border: 1px solid var(--pro-line); border-radius: 14px; background: var(--pro-surface); }
.ops-block h2 { margin: 0; color: var(--pro-text); font-size: 17px; line-height: 1.35; }
.muted { color: var(--pro-muted); }
.stat-grid, .live-grid, .analysis-grid, .finance-charts, .finance-grid, .links-grid { display: grid; gap: 12px; }
.stat-grid { margin-top: 14px; grid-template-columns: repeat(4, minmax(0, 1fr)); }
.stat-tile { display: flex; flex-direction: column; gap: 6px; min-width: 0; padding: 13px 14px; border: 1px solid var(--pro-line); border-top: 3px solid var(--pro-accent-line); border-radius: 10px; background: var(--pro-subtle); }
.stat-tile.points { border-top-color: var(--pro-good); }
.stat-tile.cost { border-top-color: var(--pro-warning-text); }
.stat-tile.margin { border-color: var(--pro-accent-line); border-top-color: var(--pro-primary); background: var(--pro-tint); }
.stat-tile h3, .stat-tile p { margin: 0; }
.stat-tile h3 { color: var(--pro-text); font-size: 13px; }
.stat-tile .stat-value { color: var(--pro-text); font-size: clamp(21px, 2.2vw, 31px); line-height: 1.2; font-weight: 700; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.stat-value small, .finance-grid small { font-size: 11px; font-weight: 500; color: var(--pro-muted); }
.stat-note { font-size: 12px; color: var(--pro-muted); }
.live-grid { grid-template-columns: minmax(0, 1.3fr) minmax(0, .8fr) minmax(0, 1fr); align-items: stretch; }
.queue-summary { display: grid; grid-template-columns: repeat(6, minmax(0, 1fr)); gap: 8px; margin-top: auto; padding-top: 10px; }
.queue-summary-item { display: flex; min-width: 0; align-items: baseline; justify-content: space-between; gap: 6px; padding: 9px 10px; border: 1px solid var(--pro-line); border-radius: 8px; background: var(--pro-subtle); }
.queue-summary-item:nth-child(-n+3) { grid-column: span 2; }
.queue-summary-item:nth-child(n+4) { grid-column: span 3; }
.queue-summary-item small { min-width: 0; color: var(--pro-muted); font-size: 11px; line-height: 1.35; }
.queue-summary-item strong { color: var(--pro-text); font-size: 19px; line-height: 1; font-variant-numeric: tabular-nums; }
.queue-summary-warning { border-color: var(--pro-warning-line); background: var(--pro-warning-bg); }
.queue-summary-warning strong { color: var(--pro-warning-text); }
.queue-block { display: flex; flex-direction: column; }
.trend-kpi { color: var(--pro-muted); }
.trend-kpi strong { font-size: 18px; color: var(--pro-text); margin-right: 4px; font-variant-numeric: tabular-nums; }
.finance-grid dt { font-size: 12px; }
.finance-grid dd { margin: 1px 0 0; font-size: 19px; font-weight: 600; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.resource-list { display: grid; gap: 9px; margin: 12px 0 0; }
.resource-list > div { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 1px 5px; }
.resource-list dd { margin: 0; font-weight: 700; font-variant-numeric: tabular-nums; }
.resource-list meter, .resource-list p { grid-column: 1 / -1; }
.resource-list meter { width: 100%; height: 10px; accent-color: var(--pro-primary); }
.resource-list meter::-webkit-meter-optimum-value { background: var(--pro-primary); }
.resource-list .footnote { margin: 2px 0 0; }
.wallet-reservation-meter { display: flex; width: 100%; height: 10px; margin-top: 8px; overflow: hidden; border-radius: 999px; background: var(--pro-subtle); }
.wallet-reservation-available { flex: 1; background: var(--pro-line); }
.wallet-reservation-held { flex: none; min-width: 2px; background: var(--pro-warning-text); }
.worker-status { margin-top: 12px; padding-top: 12px; border-top: 1px solid var(--pro-line); }
.worker-status h3, .finance-charts h3 { margin: 0; color: var(--pro-text); font-size: 14px; }
.worker-controls { display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap; margin-top: 6px; }
.worker-status p { margin: 6px 0 0; }
.worker-last-error { padding: 7px 9px; border: 1px solid var(--pro-warning-line); border-radius: 7px; background: var(--pro-warning-bg); color: var(--pro-warning-text); font-size: 12px; overflow-wrap: anywhere; }
.footnote { margin: 9px 0 0; font-size: 12px; }
.stability-list { list-style: none; display: grid; gap: 6px; padding: 0; margin: 12px 0 0; }
.stability-list button { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 3px 8px; width: 100%; padding: 7px 9px; background: var(--pro-warning-bg); color: var(--pro-text); border: 1px solid var(--pro-warning-line); border-radius: 7px; text-align: left; cursor: pointer; }
.stability-list button:hover, .stability-list button:focus-visible { border-color: var(--pro-warning-text); }
.model-identity { display: inline-flex; min-width: 0; align-items: center; gap: 5px; }
.stability-list strong, .stability-list small { white-space: nowrap; font-variant-numeric: tabular-nums; }
.stability-track { height: 5px; overflow: hidden; border-radius: 999px; background: var(--pro-warning-line); }
.stability-track span { height: 100%; display: block; background: var(--pro-warning-text); border-radius: inherit; }
.stability-list small { color: var(--pro-warning-text); }
.analysis-grid { grid-template-columns: minmax(0, 1.45fr) minmax(0, 1fr); }
.chart-scroll { overflow-x: auto; }
.trend-detail summary { color: var(--pro-primary); cursor: pointer; padding: 6px 0; width: fit-content; }
table { border-collapse: collapse; width: 100%; text-align: left; }
th, td { border-bottom: 1px solid var(--pro-line); padding: 5px 7px; white-space: nowrap; font-variant-numeric: tabular-nums; }
.rank-controls { margin-top: 10px; }
.rank-figure { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 230px), 1fr)); gap: 8px; align-items: center; min-width: 0; }
.rank-key { display: grid; gap: 7px; list-style: none; margin: 0; padding: 0; font-size: 12px; }
.rank-key li { display: grid; grid-template-columns: 8px minmax(0, 1fr) auto; gap: 6px; align-items: center; }
.rank-dot { width: 8px; height: 8px; border-radius: 50%; }
.model-ellipsis, .rank-key strong { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rank-key strong { max-width: 64px; font-variant-numeric: tabular-nums; }
.empty-copy { padding: 14px 0 0; margin-bottom: 0; color: var(--pro-muted); }
.finance-charts { grid-template-columns: repeat(2, minmax(0, 1fr)); margin-top: 12px; }
.finance-charts > div { min-width: 0; padding: 12px; border: 1px solid var(--pro-line); border-radius: 9px; }
.finance-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); margin: 12px 0 0; }
.finance-grid > div { padding: 8px 11px; border-radius: 8px; background: var(--pro-subtle); }
.recent-table { margin-top: 12px; }
.task-id, .task-time { display: block; color: var(--pro-muted); font-size: 12px; }
.links-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); margin-top: 12px; gap: 8px; }
.links-grid button { padding: 9px 10px; border: 1px solid var(--pro-line); border-radius: 8px; background: var(--pro-subtle); text-align: left; color: var(--pro-primary); cursor: pointer; }
.links-grid button:hover { background: var(--pro-tint); }
.links-grid button > span { display: block; color: var(--pro-muted); font-size: 12px; }
@media (max-width: 1100px) { .live-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); grid-auto-rows: 1fr; } }
@media (max-width: 800px) { .stat-grid, .links-grid, .finance-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } .analysis-grid, .finance-charts { grid-template-columns: minmax(0, 1fr); } }
@media (max-width: 580px) { .live-grid, .rank-figure { grid-template-columns: minmax(0, 1fr); } .live-grid { grid-auto-rows: auto; } .queue-summary { grid-template-columns: repeat(2, minmax(0, 1fr)); } .queue-summary-item:nth-child(n) { grid-column: span 1; } .queue-summary-item:last-child:nth-child(odd) { grid-column: span 2; } .ops-block { padding: 12px; } .stat-tile { padding: 9px; } }
</style>
