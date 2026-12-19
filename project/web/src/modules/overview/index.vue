<script setup lang="ts">
import { AppstoreOutlined, FundOutlined, SafetyCertificateOutlined, ThunderboltOutlined, WalletOutlined } from '@ant-design/icons-vue'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ApiError, formatActualCharge } from '../../api/client'
import type { Generation, Membership, UsageAlert, UsageAlerts, UsageDashboard, UsageDetailFilter, UsageDetailItem, UsageWindow, Wallet } from '../../api/types'
import ModelIcon from '../../components/ModelIcon.vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { generationStatusLabel, inProgressStatuses } from '../generations/status'
import UsageCharts from './UsageCharts.vue'
import { otherModel } from './presentation'
import { dashboardBucketLabel, dashboardTimestamp, periodChange, sumPointValues } from './dashboard-format'

const props = defineProps<{ state: WorkspaceState }>()
const loading = ref(false)
const errors = ref<Record<string, string>>({})
const wallet = ref<Wallet | null>(null)
const membership = ref<Membership | null>(null)
const tasks = ref<Generation[]>([])
const loadedAt = ref('')
let epoch = 0
const range = ref<UsageWindow>('7d')
const ranges = [{ value: '24h', label: '最近 24 小时' }, { value: '7d', label: '近 7 天' }] as const
const report = ref<UsageDashboard | null>(null)
const compare = ref(false)
const selectedModel = ref<string | null>(null)
const trendsLoading = ref(false)
const trendsError = ref('')
let trendRequest: AbortController | undefined
let detailRequest: AbortController | undefined
const alerts = ref<UsageAlerts | null>(null)
const details = ref<UsageDetailFilter | null>(null)
const detailItems = ref<UsageDetailItem[]>([])
const detailCursor = ref('')
const detailError = ref('')
const detailLoading = ref(false)
const timezone = computed(() => report.value?.timezone || 'Asia/Shanghai')
const knownBucketLabel = (start: string) => dashboardBucketLabel(start, range.value, timezone.value)
const modelNames = computed(() => new Map(report.value?.series.map(row => [row.model_id ?? otherModel, row.model_name])))
const modelCalls = computed(() => {
  const current = report.value?.current
  if (!current?.totals) return []
  const counts = new Map(current.models.map(row => [row.model_id, row.metrics.calls]))
  const named = (report.value?.series ?? []).flatMap(row => {
    const count = row.model_id === null ? 0 : (counts.get(row.model_id) ?? 0)
    return row.model_id !== null && count > 0 ? [{ model: row.model_id, label: row.model_name, count }] : []
  })
  const other = current.totals.calls - named.reduce((total, row) => total + row.count, 0)
  return other > 0 ? [...named, { model: otherModel, label: '其他', count: other }] : named
})
const keyTrend = computed(() => (report.value?.current.trend ?? []).map((bucket, index) => ({
  bucket: bucket.start, label: knownBucketLabel(bucket.start), count: bucket.api_calls,
  previousCount: report.value?.previous.trend[index]?.api_calls ?? null,
})))
const keyTrends = computed(() => {
  const data = report.value
  if (!data) return []
  const keys = new Map(data.key_options.filter(key => key.status !== 'revoked').map(key => [key.key_id, key.alias]))
  const mapPeriod = (buckets: typeof data.current.trend, discover: boolean) => buckets.map(bucket => {
    if (!bucket.key_calls) return null
    const counts = new Map<string, number>()
    for (const row of bucket.key_calls) {
      if (discover && !keys.has(row.key_id)) keys.set(row.key_id, row.alias)
      counts.set(row.key_id, row.calls)
    }
    return counts
  })
  const current = mapPeriod(data.current.trend, true)
  const previous = mapPeriod(data.previous.trend, compare.value)
  return [...keys].map(([id, alias]) => ({ id, alias: alias || '未命名 API Key', points: keyTrend.value.map((point, i) => ({
    ...point, count: current[i] ? current[i]!.get(id) ?? 0 : null,
    previousCount: previous[i] ? previous[i]!.get(id) ?? 0 : null,
  })) }))
})
const modelNet = computed(() => (report.value?.current.trend ?? []).map(bucket => ({
  bucket: bucket.start, label: knownBucketLabel(bucket.start), incomplete: bucket.source === 'missing',
  models: bucket.series.map(({ model_id, metrics }) => ({ model: model_id ?? otherModel, label: modelNames.value.get(model_id ?? otherModel), charge: metrics.charged_points, refund: metrics.refunded_points, net: metrics.net_points })),
})))
const comparison = computed(() => {
  const data = report.value
  if (!data) return { calls: null, points: null }
  // Match elapsed, completed buckets on both sides; do not compare a partial hour/day with the whole slot.
  const comparable = data.current.trend.flatMap((bucket, i) => Date.parse(bucket.end) <= Date.parse(data.as_of) && data.previous.trend[i]
    ? [[bucket, data.previous.trend[i]] as const] : [])
  if (!comparable.length || comparable.some(([a, b]) => !a.metrics || !b.metrics || a.api_calls == null || b.api_calls == null)) return { calls: null, points: null }
  return {
    calls: periodChange(comparable.reduce((n, [a]) => n + (a.api_calls ?? 0), 0), comparable.reduce((n, [, b]) => n + (b.api_calls ?? 0), 0)),
    points: periodChange(sumPointValues(comparable.map(([a]) => a.metrics!.net_points)), sumPointValues(comparable.map(([, b]) => b.metrics!.net_points))),
  }
})
const membershipLabel = computed(() => {
  if (!membership.value) return '—'
  if (!membership.value.active) return membership.value.redeemed_count ? '已到期' : '未激活'
  const remaining = Date.parse(membership.value.expires_at ?? '') - Date.now()
  if (!Number.isFinite(remaining)) return '有效使用中'
  if (remaining <= 0) return '已到期'
  return remaining < 86_400_000 ? '不足 1 天' : `剩余 ${Math.floor(remaining / 86_400_000)} 天`
})
const cards = computed(() => [
  { key: 'calls', icon: ThunderboltOutlined, title: 'API Key 调用', value: report.value?.current.api?.calls?.toLocaleString('zh-CN') ?? '—', note: '所有 API Key', compare: comparison.value.calls },
  { key: 'models', icon: AppstoreOutlined, title: '使用模型', value: report.value?.current.totals ? (report.value.current.model_count ?? '—') : '—', note: '全渠道 · 有调用的模型' },
  { key: 'points', icon: FundOutlined, title: '净消耗积分', value: props.state.formatPoints(report.value?.current.totals?.net_points), note: report.value?.current.totals ? `实扣 ${props.state.formatPoints(report.value.current.totals.charged_points)} · 已退 ${props.state.formatPoints(report.value.current.totals.refunded_points)}` : '实扣 − 已退', compare: comparison.value.points },
  { key: 'wallet', icon: WalletOutlined, title: '当前可用积分', value: props.state.formatPoints(wallet.value?.available_points), note: `预占 ${props.state.formatPoints(wallet.value?.reserved_points)} 积分 · 不受范围影响`, open: () => props.state.chooseTab('积分钱包') },
])
const userLinks = [
  { label: '管理 API Key', tab: 'API Key' },
  { label: '探索模型目录', tab: '模型目录' },
  { label: '分享关系', tab: '邀请码' },
]
const allTasks = () => props.state.chooseTab('生成任务', {})
const statusColor = (status: string) => status === 'succeeded' ? 'success' : status === 'failed' ? 'error'
  : inProgressStatuses.includes(status) ? 'processing' : status === 'submit_unknown' ? 'warning' : 'default'

async function loadTrends(nextRange = range.value) {
  trendRequest?.abort()
  closeDetails()
  const request = new AbortController()
  trendRequest = request
  range.value = nextRange
  selectedModel.value = null
  trendsLoading.value = true
  trendsError.value = ''
  report.value = null
  try {
    const result = await props.state.api.usageDashboard(nextRange, undefined, request.signal)
    if (!request.signal.aborted) report.value = result
  } catch (error) {
    if (!request.signal.aborted) {
      trendsError.value = error instanceof Error ? error.message : '加载失败，请稍后重试'
      if (error instanceof ApiError && error.status === 401) await props.state.refreshProfile()
    }
  } finally {
    if (!request.signal.aborted) trendsLoading.value = false
  }
}

function closeDetails() {
  detailRequest?.abort()
  details.value = null
  detailItems.value = []; detailCursor.value = ''; detailError.value = ''; detailLoading.value = false
}

async function readDetails(append = false) {
  if (!details.value || detailLoading.value) return
  detailRequest?.abort()
  const request = new AbortController()
  detailRequest = request
  detailLoading.value = true
  detailError.value = ''
  try {
    const page = await props.state.api.usageDetails(details.value, append ? detailCursor.value : '', request.signal)
    if (!request.signal.aborted) {
      detailItems.value = append ? [...detailItems.value, ...page.items] : page.items
      detailCursor.value = page.next_cursor ?? ''
    }
  } catch (error) {
    if (!request.signal.aborted) detailError.value = error instanceof Error ? error.message : '明细加载失败'
  } finally {
    if (!request.signal.aborted) detailLoading.value = false
  }
}

function openBucket(selection: { bucket: string; model?: string; keyId?: string; source: 'key-trend' | 'model-net' }) {
  if (selection.model === otherModel) return
  const data = report.value
  const bucket = data?.current.trend.find(row => row.start === selection.bucket)
  if (!data || !bucket || bucket.source === 'missing') return
  closeDetails()
  details.value = {
    kind: selection.source === 'key-trend' ? 'calls' : 'points', start: bucket.start,
    end: Date.parse(bucket.end) <= Date.parse(data.as_of) ? bucket.end : data.as_of,
    ...(selection.model ? { model_id: selection.model } : {}),
    ...(selection.keyId ? { key_id: selection.keyId } : {}),
  }
  if (Date.parse(details.value.end) <= Date.parse(bucket.start)) { closeDetails(); return }
  void readDetails()
}

function alertTitle(row: UsageAlert) {
  if (row.kind === 'settlement_pending') return '任务待结算'
  if (row.kind === 'media_expiring') return `结果即将到期${row.expires_at ? ` · ${dashboardTimestamp(row.expires_at, timezone.value)}` : ''}`
  return `${row.key_alias || 'API Key'} · 剩余 ${props.state.formatPoints(row.remaining_points)} 积分`
}

async function openAlert(row: UsageAlert) {
  const { state } = props
  if (row.kind !== 'key_low_quota' && row.job_id) return state.openRecentGeneration(row.job_id)
  await state.chooseTab('API Key')
  const key = state.keys.find(key => key.key_id === row.key_id)
  if (key && state.currentTab === 'API Key') await state.viewKey(key)
}

async function load() {
  if (loading.value) return
  const current = ++epoch
  loading.value = true
  errors.value = {}
  const api = props.state.api
  async function capture<T>(name: string, request: () => Promise<T>, accept: (value: T) => void) {
    try {
      const value = await request()
      if (current === epoch) accept(value)
    } catch (error) {
      if (current !== epoch) return
      errors.value = { ...errors.value, [name]: error instanceof Error ? error.message : '加载失败，请稍后重试' }
      if (error instanceof ApiError && error.status === 401) await props.state.refreshProfile()
    }
  }
  const trends = loadTrends()
  await Promise.all([
    capture('wallet', () => api.wallet(), value => { wallet.value = value }),
    capture('membership', () => api.membership(), value => { membership.value = value }),
    capture('tasks', () => api.generations('media', '', '', false, 5), page => { tasks.value = page.items }),
    capture('alerts', () => api.usageAlerts(), value => { alerts.value = value }),
    trends,
  ])
  if (current === epoch) {
    loading.value = false
    loadedAt.value = new Date().toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
  }
}

onMounted(load)
onBeforeUnmount(() => { epoch++; trendRequest?.abort(); detailRequest?.abort() })
</script>

<template>
  <div class="creator-overview">
    <header class="overview-heading">
      <div>
        <div class="eyebrow">创作工作台</div>
        <h1>创作用量概览</h1>
        <p>查看模型调用、积分消耗和近期生成任务。</p>
      </div>
      <div class="overview-actions">
        <a-button class="hero-action" :disabled="state.busy" @click="state.chooseTab('激活码')"><template #icon><SafetyCertificateOutlined /></template>会员：{{ membershipLabel }}</a-button>
        <span v-if="loadedAt" class="updated-at">更新于 {{ loadedAt }}</span>
      </div>
    </header>

    <a-alert v-if="alerts?.items.length" type="warning" show-icon message="待处理提醒">
      <template #description>
        <a-space wrap>
          <a-button v-for="(row, i) in alerts.items" :key="`${row.kind}-${row.job_id || row.key_id || i}`" size="small" :disabled="state.busy" @click="openAlert(row)">{{ alertTitle(row) }} →</a-button>
          <span v-if="alerts.truncated" class="muted">这里只显示部分提醒</span>
        </a-space>
      </template>
    </a-alert>
    <a-alert v-else-if="errors.alerts" type="info" show-icon message="暂时无法检查待处理提醒" />

    <section class="summary-grid" aria-label="用量指标" :aria-busy="loading || trendsLoading">
      <article v-for="card in cards" :key="card.key" :class="['summary-card', `summary-${card.key}`]">
        <div class="summary-title"><span class="summary-icon" aria-hidden="true"><component :is="card.icon" /></span>{{ card.title }}</div>
        <strong class="summary-value">{{ errors[card.key] ? '—' : card.value }}</strong>
        <span class="summary-note" :title="errors[card.key] || undefined">{{ errors[card.key] ? '暂无法加载' : card.note }}</span>
        <span v-if="card.compare" class="summary-comparison">较上一周期 {{ card.compare }}</span>
        <a-button v-if="card.open" size="small" type="link" class="summary-action" :disabled="state.busy" @click="card.open">查看积分流水 →</a-button>
      </article>
    </section>

    <section class="trend-section" aria-labelledby="overview-trends">
      <div class="section-heading">
        <div><h2 id="overview-trends">使用分析</h2><p class="muted">{{ timezone }} · 今天实时统计，历史读取汇总；仅对比已结束的时段。</p></div>
        <div class="range-buttons">
          <div class="range-options" role="group" aria-label="选择统计范围">
            <a-button v-for="option in ranges" :key="option.value" :aria-pressed="range === option.value" :type="range === option.value ? 'primary' : 'text'" @click="range !== option.value && loadTrends(option.value)">{{ option.label }}</a-button>
          </div>
          <a-checkbox v-model:checked="compare">显示上一周期</a-checkbox>
        </div>
      </div>
      <a-alert v-if="trendsError" type="error" show-icon message="趋势加载失败" :description="trendsError">
        <template #action><a-button size="small" @click="loadTrends()">重试</a-button></template>
      </a-alert>
      <template v-else>
        <a-alert v-if="report && !report.current.complete" type="info" show-icon message="历史汇总尚未全部就绪；缺失时段不计为零。" />
        <UsageCharts :model-calls="modelCalls" :key-trend="keyTrend" :key-trends="keyTrends" :model-net="modelNet" :selected-model="selectedModel" :compare="compare" :loading="trendsLoading"
          @select-model="selectedModel = $event" @select-bucket="openBucket" />
      </template>
    </section>

    <a-drawer :open="!!details" :width="'min(100vw, 550px)'" :title="details?.kind === 'calls' ? 'API Key 调用明细' : '积分入账明细'" @close="closeDetails">
      <template v-if="details">
        <a-space wrap class="detail-filters">
          <a-tag>{{ dashboardTimestamp(details.start, timezone) }} – {{ dashboardTimestamp(details.end, timezone) }}</a-tag>
          <a-tag v-if="details.model_id">
            <span class="model-identity">
              <ModelIcon :model-id="details.model_id" size="small" />
              <span>{{ modelNames.get(details.model_id) || details.model_id }}</span>
            </span>
          </a-tag>
          <a-tag>{{ details.kind === 'points' ? '全部渠道' : '全部 API Key' }}</a-tag>
        </a-space>
        <a-alert v-if="detailError" show-icon type="error" :message="detailError"><template #action><a-button size="small" @click="readDetails(!!detailItems.length)">重试</a-button></template></a-alert>
        <a-spin :spinning="detailLoading">
          <a-empty v-if="!detailItems.length && !detailError && !detailLoading" description="该时段没有符合条件的明细" />
          <ul v-if="detailItems.length" class="detail-list">
            <li v-for="(item, i) in detailItems" :key="`${item.job_id}-${item.occurred_at}-${i}`">
              <div>
                <strong class="model-identity">
                  <ModelIcon v-if="item.model_id" :model-id="item.model_id" size="small" />
                  <span>{{ item.model || item.model_id || '未归属模型' }}</span>
                </strong>
                <span class="muted">{{ dashboardTimestamp(item.occurred_at, timezone) }} · {{ item.key_alias || (item.job_id ? '非 Key 调用' : '无任务归属') }}</span>
              </div>
              <div class="detail-amount"><strong v-if="item.entry_type">{{ item.entry_type === 'refund' ? '退还' : '实扣' }} {{ state.formatPoints(item.entry_type === 'refund' ? item.points?.replace(/^-/, '') : item.points) }}</strong><span v-else>{{ item.status ? generationStatusLabel(item.status) : '—' }}</span></div>
            </li>
          </ul>
          <a-button v-if="detailCursor && !detailError" :loading="detailLoading" @click="readDetails(true)">加载更多</a-button>
        </a-spin>
      </template>
    </a-drawer>

    <a-card class="recent-section" title="最近生成 · 图片与视频" :loading="loading && !tasks.length && !errors.tasks">
      <template #extra><a-button type="link" :disabled="state.busy" @click="allTasks">全部任务 →</a-button></template>
      <a-alert v-if="errors.tasks" type="error" show-icon message="近期任务加载失败" :description="errors.tasks" />
      <a-table v-else :data-source="tasks" :pagination="false" :scroll="{ x: 675 }" row-key="id" size="small">
        <template #emptyText>暂无图片或视频任务</template>
        <a-table-column key="model" title="模型">
          <template #default="{ record }">
            <div class="model-identity">
              <ModelIcon :model-id="record.model_id || record.model" :upstream="record.icon" />
              <span>{{ record.model }}</span>
            </div>
          </template>
        </a-table-column>
        <a-table-column key="type" title="类型"><template #default="{ record }">{{ record.type === 'image' ? '图片' : '视频' }}</template></a-table-column>
        <a-table-column key="status" title="状态"><template #default="{ record }"><a-tag :color="statusColor(record.status)">{{ generationStatusLabel(record.status) }}</a-tag></template></a-table-column>
        <a-table-column key="actual_charged_points" title="实扣积分"><template #default="{ record }">{{ formatActualCharge(record) }}</template></a-table-column>
        <a-table-column key="refunded_points" title="已退积分"><template #default="{ record }">{{ state.formatPoints(record.refunded_points) }}</template></a-table-column>
        <a-table-column key="created_at" title="创建时间"><template #default="{ record }">{{ state.formatTime(record.created_at) }}</template></a-table-column>
        <a-table-column key="actions" title="操作"><template #default="{ record }">
          <a-button type="link" size="small" :disabled="state.busy" @click="state.openRecentGeneration(record.id)">详情</a-button>
          <a-button v-if="record.download_available" type="link" size="small" :disabled="state.busy" @click="state.downloadGeneration(record)">下载</a-button>
        </template></a-table-column>
      </a-table>
    </a-card>

    <a-card class="recent-section" title="快速导航">
      <a-space wrap :size="12"><a-button v-for="link in userLinks" :key="link.tab" :disabled="state.busy" @click="state.chooseTab(link.tab)">{{ link.label }} →</a-button></a-space>
    </a-card>
  </div>
</template>

<style scoped>
.creator-overview { display: grid; gap: 24px; }
.overview-heading, .section-heading { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; }
.overview-heading { padding: clamp(16px, 3vw, 32px); border: 1px solid var(--pro-hero-line); border-radius: 16px; color: var(--pro-on-hero); background: var(--pro-hero-bg); box-shadow: var(--pro-shadow); }
.overview-heading h1 { margin: 7px 0 5px; font-size: clamp(25px, 4vw, 34px); line-height: 1.2; }
.overview-heading p { margin: 0; color: var(--pro-on-hero-muted); font-size: 14px; }
.eyebrow { width: fit-content; padding: 3px 9px; border: 1px solid var(--pro-hero-line); border-radius: 999px; color: var(--pro-hero-highlight); font-size: 12px; font-weight: 650; }
.overview-actions { display: grid; justify-items: end; gap: 16px; }
.hero-action:not(:disabled) { background: var(--pro-hero-panel); border-color: var(--pro-hero-line); color: var(--pro-on-hero); }
.hero-action:not(:disabled):hover { background: var(--pro-hero-panel); border-color: var(--pro-hero-highlight); color: var(--pro-hero-highlight); }
.updated-at { color: var(--pro-on-hero-muted); font-size: 12px; }
.section-heading h2 { margin: 0; font-size: 19px; }
.section-heading p { margin: 4px 0 0; }
.summary-grid { display: grid; gap: 14px; grid-template-columns: repeat(4, minmax(0, 1fr)); }
.summary-card { --metric-accent: var(--pro-data-1); min-width: 0; display: flex; flex-direction: column; gap: 7px; padding: 15px 16px; border-radius: 12px; border: 1px solid var(--pro-line); background: var(--pro-surface); color: var(--pro-text); text-align: start; box-shadow: var(--pro-shadow); }
.summary-models { --metric-accent: var(--pro-data-3); }
.summary-points { --metric-accent: var(--pro-data-4); }
.summary-wallet { --metric-accent: var(--pro-data-2); background: linear-gradient(145deg, var(--pro-info-bg), var(--pro-surface)); border-color: var(--pro-info-line); }
.summary-title, .summary-action, .summary-note { font-size: 13px; }
.summary-title { display: flex; align-items: center; gap: 9px; font-weight: 600; }
.summary-icon { display: grid; flex: none; place-items: center; width: 30px; height: 30px; border-radius: 8px; color: var(--metric-accent); background: color-mix(in srgb, var(--metric-accent) 14%, var(--pro-surface)); font-size: 16px; }
.summary-value { font-size: clamp(20px, 2.3vw, 29px); line-height: 1.2; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.summary-note { color: var(--pro-muted); flex: 1; }
.summary-action { color: var(--pro-info-text); align-self: flex-start; padding-inline: 0; }
.summary-comparison { align-self: flex-start; padding: 2px 7px; border-radius: 6px; background: var(--pro-info-bg); color: var(--pro-info-text); font-size: 12px; }
.trend-section { display: grid; gap: 14px; }
.range-buttons, .range-options { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
.range-options { gap: 3px; padding: 3px; border-radius: 9px; border: 1px solid var(--pro-line); background: var(--pro-surface); }
.detail-filters { margin-bottom: 12px; }
.detail-filters :deep(.ant-tag) { white-space: normal; }
.detail-list { margin: 0 0 16px; padding: 0; list-style: none; }
.detail-list li { padding: 12px 0; border-bottom: 1px solid var(--pro-line); display: flex; justify-content: space-between; align-items: center; gap: 12px; overflow-wrap: anywhere; }
.detail-amount { white-space: nowrap; }
.recent-section { min-width: 0; box-shadow: var(--pro-shadow); }
.model-identity { display: flex; align-items: center; gap: 8px; overflow-wrap: anywhere; }
@media (max-width: 1100px) { .summary-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@media (max-width: 600px) { .overview-actions { justify-items: start; } }
@media (max-width: 400px) { .summary-grid { grid-template-columns: minmax(0, 1fr); } }
</style>
