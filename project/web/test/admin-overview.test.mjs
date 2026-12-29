import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { compileScript, parse } from 'vue/compiler-sfc'
import { createRenderer, nextTick } from 'vue'
import { ApiClient } from '../src/api/client.ts'
import { createMockApi } from './fixtures/mock.ts'
import { chartColors } from '../src/components/chart-colors.ts'
import { activityChart, aiPressureChart, businessQueueChart, dollarsChart, pointsChart, rankChart, rankSwatch } from '../src/modules/admin-overview/charts.ts'
import { availableHistory, count, decimal, generationSuccessRate, gib, lastCoveredDay, percent, pressureLatency, pressureTimeoutRate, taskSuccessRate, totalCalls, workerExecutionCounts } from '../src/modules/admin-overview/presentation.ts'

test('worker counts show actual pool capacity and distinguish unavailable from idle', () => {
  const workers = [
    { kind: 'processing', active: 3, capacity: 100 },
    { kind: 'billing', active: 0, capacity: 100 },
    { kind: 'processing_failed', active: 2, capacity: 20 },
    { kind: 'billing_failed', active: 0, capacity: 20 },
  ]
  const counts = workerExecutionCounts({ state: 'busy', workers })
  assert.deepEqual(counts.map(({ value, capacity }) => [value, capacity]), [[3, 100], [0, 100], [2, 20], [0, 20]])
  assert.equal(counts[2].percent, 10)
  assert.equal(count(workerExecutionCounts({ state: 'stale', workers })[0].value), '—')
  assert.equal(count(workerExecutionCounts({ state: 'idle' })[0].value), '—')
  assert.equal(count(workerExecutionCounts({ state: 'idle', workers: [{ kind: 'billing', active: 101, capacity: 100 }] })[1].value), '—')
})

test('live queue and pressure charts fill the spare height of their cards', () => {
  const view = readFileSync(new URL('../src/modules/admin-overview/index.vue', import.meta.url), 'utf8')
  for (const chart of ['queue', 'pressure']) {
    assert.match(view, new RegExp(`class="live-chart-slot ${chart}-chart-slot"[\\s\\S]*?<EChart[^>]*:option="${chart}Option"[^>]*height="fill"`))
  }
  assert.match(view, /\.queue-block, \.pressure-card \{ display: flex; flex-direction: column;/)
  assert.match(view, /\.queue-chart-slot \{ min-height: 128px;/)
  assert.doesNotMatch(view, /\.queue-block \{[^}]*align-self: start/)
  assert.match(view, /\.live-chart-slot \{[^}]*flex: 1 0 auto;/)
  assert.match(view, /\.live-chart-slot > \.chart-stage \{ position: absolute; inset: 0;/)
  assert.doesNotMatch(view, /queue-stages|queue-summary|queue-details/)
  assert.match(view, /\.resource-capacity > span, \.sample-time time \{ white-space: nowrap;/)
})

test('live tasks retain worker visibility without the outdated realtime text gate', () => {
  const view = readFileSync(new URL('../src/modules/admin-overview/index.vue', import.meta.url), 'utf8')
  assert.match(view, /本节点 Worker · 正在执行/)
  assert.doesNotMatch(view, /realtime_text_dispatch|实时文本派发|等待出站|平台限流|分钟放行/)
})

test('server resources use rings only in two columns and bars everywhere else', () => {
  const view = readFileSync(new URL('../src/modules/admin-overview/index.vue', import.meta.url), 'utf8')
  assert.match(view, /\.resource-list \{[^}]*flex: 1 0 auto;/)
  assert.match(view, /@container overview-live \(min-width: 640px\) \{\s*\.live-grid \{ grid-template-columns: repeat\(2, minmax\(0, 1fr\)\);/)
  assert.match(view, /@container overview-live \(min-width: 940px\) \{\s*\.live-grid \{ grid-template-columns: minmax\(0, 1\.1fr\) repeat\(2, minmax\(0, 1fr\)\);/)
  assert.match(view, /\.resource-metric meter \{ display: block;/)
  assert.match(view, /\.resource-ring \{ display: none; \}/)
  const ringLayout = view.match(/@container overview-live \(640px <= width < 940px\) \{([\s\S]*?)\n\}/)?.[1]
  assert.ok(ringLayout)
  assert.match(ringLayout, /\.resource-ring-metric meter \{ display: none; \}/)
  assert.match(ringLayout, /\.resource-ring \{ display: block;[^}]*aspect-ratio: 1;/)
  assert.match(ringLayout, /\.resource-disk \{ grid-row: 2; grid-column: 1 \/ 3;/)
  assert.equal((view.match(/class="resource-ring-fill"/g) ?? []).length, 2)
})

test('worker tiles stay in two columns unless the queue card is exceptionally narrow', () => {
  const view = readFileSync(new URL('../src/modules/admin-overview/index.vue', import.meta.url), 'utf8')
  assert.match(view, /\.queue-block \{ container: overview-queue \/ inline-size;/)
  assert.match(view, /\.queue-workers \{[^}]*grid-template-columns: repeat\(2, minmax\(0, 1fr\)\);/)
  assert.match(view, /@container overview-queue \(width < 12rem\)\s*\{[^]*?\.queue-workers \{ grid-template-columns: minmax\(0, 1fr\);/)
  assert.match(view, /\.queue-workers > div \{[^}]*grid-template-columns: minmax\(0, 1fr\) auto;/)
  assert.match(view, /\.queue-workers dd \{[^}]*text-align: end; white-space: nowrap;/)
})

test('analysis panels align and keep the same height across chart/list swaps', () => {
  const view = readFileSync(new URL('../src/modules/admin-overview/index.vue', import.meta.url), 'utf8')
  for (const [id, mode] of [['trend', 'trendView'], ['ranking', 'rankingView'], ['finance', 'financeView']]) {
    const section = view.split(`aria-labelledby="ops-${id}"`)[1].split('</section>')[0]
    assert.ok(section.includes(`v-model:value="${mode}"`))
    assert.ok(section.includes(`:key="${mode}" class="analysis-viewport"`))
    assert.match(section, /class="chart-scroll" data-local-table-scroll tabindex="0"/)
    assert.doesNotMatch(section, /<details/)
  }
  assert.match(view, /\.analysis-grid \{[^}]*align-items: stretch;/)
  assert.match(view, /\.analysis-grid \.analysis-viewport \{ block-size: 240px; flex-shrink: 0;/)
  assert.equal((view.match(/<footer[^>]+class="muted analysis-note"/g) ?? []).length, 2)
  assert.match(view, /\.analysis-grid \.analysis-note \{ margin-block-start: auto; padding-block-start: 9px;/)
  assert.match(view, /\.analysis-grid \.chart-scroll \{ max-height: 100%;/)
  assert.doesNotMatch(view, /aria-label="(?:每日使用趋势|模型排行)指标"/)
  assert.match(view, /\.chart-scroll \{ max-height: min\(320px, 55vh\); overflow: auto;/)
  assert.doesNotMatch(view, /analysis-view-in/)
})

test('overview charts have transparent backgrounds without an inset finance card', () => {
  const view = readFileSync(new URL('../src/modules/admin-overview/index.vue', import.meta.url), 'utf8')
  const glass = readFileSync(new URL('../src/styles/liquid-glass.css', import.meta.url), 'utf8')
  const charts = [...view.matchAll(/<EChart\b[^\n]*/g)]
  assert.equal(charts.length, 6)
  for (const [chart] of charts) assert.match(chart, /class="chart-stage"/)
  assert.match(view, /\.chart-stage \{ background: transparent; \}/)
  assert.doesNotMatch(view, /\.finance-charts > div\s*\{[^}]*(?:background|border|box-shadow)\s*:/)
  assert.doesNotMatch(glass, /\.finance-charts/)
})

const pressureLegacy = {
  scope: 'local_process', sampled_at: '2026-12-19T00:05:00Z', active: { total: 6, text: 4, video: 0 },
  peak: 9, requests: 17, trend: [{ time: '2026-12-19T00:04:45Z', active: 9 }, { time: '2026-12-19T00:04:50Z', active: null }, { time: '2026-12-19T00:04:55Z', active: 0 }],
}
const pressureSample = {
  ...pressureLegacy,
  downstream: { ...pressureLegacy, trend: pressureLegacy.trend.map((point, index) => ({ ...point, requests: [12, null, 0][index] })) },
  upstream: { ...pressureLegacy, active: { total: 1 }, requests: 4, trend: pressureLegacy.trend.map((point, index) => ({ ...point, requests: [3, 1, 0][index] })) },
}

test('admin overview uses an authenticated, cancellable range GET and preserves partial responses', async () => {
  const body = { stats: null, stats_unavailable: true, queue: { queued: 3 }, host: { scope: 'local_host' } }
  const calls = []
  const client = new ApiClient('admin', async (url, options) => {
    calls.push({ url, ...options })
    return Response.json(body)
  })
  client.setToken('operator-access')
  assert.deepEqual(await client.adminOverview(), body)
  const controller = new AbortController()
  assert.deepEqual(await client.adminOverview(30, controller.signal), body)
  assert.deepEqual(calls.map(call => call.url), ['/api/v1/admin/overview?days=7', '/api/v1/admin/overview?days=30'])
  assert.equal(calls[1].method, 'GET')
  assert.equal(calls[1].headers.Authorization, 'Bearer operator-access')
  assert.equal(calls[1].body, undefined)
  assert.equal(calls[1].signal, controller.signal)
})

test('live and historical overview use separate authenticated, cancellable GETs', async () => {
  const calls = []
  const client = new ApiClient('admin', async (url, options) => {
    calls.push({ url, ...options })
    return Response.json(url.endsWith('/live') ? { queue: null, host: null } : { stats: null })
  })
  client.setToken('operator-access')
  const live = new AbortController(), historical = new AbortController()
  await client.adminOverviewLive(live.signal)
  await client.adminOverviewHistory(30, historical.signal)
  assert.deepEqual(calls.map(({ url, method, signal, headers }) => [url, method, signal, headers.Authorization]), [
    ['/api/v1/admin/overview/live', 'GET', live.signal, 'Bearer operator-access'],
    ['/api/v1/admin/overview/history?days=30', 'GET', historical.signal, 'Bearer operator-access'],
  ])
})

test('AI pressure uses its own authenticated, cancellable GET without defaulting missing figures', async () => {
  const calls = []
  const client = new ApiClient('admin', async (url, options) => {
    calls.push({ url, ...options })
    return Response.json(pressureSample)
  })
  client.setToken('operator-access')
  const { signal } = new AbortController()
  assert.deepEqual(await client.adminOverviewAiPressure(signal), pressureSample)
  assert.equal(calls.length, 1)
  const [call] = calls
  assert.equal(call.url, '/api/v1/admin/overview/ai-pressure')
  assert.equal(call.method, 'GET')
  assert.equal(call.headers.Authorization, 'Bearer operator-access')
  assert.equal(call.body, undefined)
  assert.equal(call.signal, signal)
})

test('AI pressure mock follows the operator session and provides consistent synthetic buckets', async () => {
  const admin = createMockApi('admin')
  await assert.rejects(admin.adminOverviewAiPressure(), { status: 401 })
  await assert.rejects(createMockApi('user').adminOverviewAiPressure(), { status: 403 })
  admin.setToken('operator-access')
  const pressure = await admin.adminOverviewAiPressure()
  assert.equal(pressure.scope, 'local_process')
  assert.equal(pressure.active.total, pressure.active.text + pressure.active.image + pressure.active.video)
  assert.equal(pressure.peak, Math.max(...pressure.trend.map(point => point.active)))
  assert.equal(pressure.trend.length, 60)
  assert.equal(Date.parse(pressure.trend[1].time) - Date.parse(pressure.trend[0].time), 5_000)
  await assert.rejects(admin.adminOverviewAiPressure(AbortSignal.abort()), { name: 'AbortError' })
})

test('admin Worker controls use authenticated idempotent POSTs', async () => {
  const calls = []
  const client = new ApiClient('admin', async (url, options) => {
    calls.push({ url, ...options })
    return Response.json({ status: 'accepted', action: url.endsWith('/run') ? 'run' : 'restart', worker: null }, { status: 202 })
  })
  client.setToken('operator-access')
  await client.triggerAdminWorker()
  await client.restartAdminWorker()
  assert.deepEqual(calls.map(({ url, method }) => [url, method]), [
    ['/api/v1/admin/overview/worker/run', 'POST'],
    ['/api/v1/admin/overview/worker/restart', 'POST'],
  ])
  for (const call of calls) {
    assert.equal(call.headers.Authorization, 'Bearer operator-access')
    assert.match(call.headers['Idempotency-Key'], /^[0-9a-f-]{36}$/)
  }
})

test('recent tasks uses its own authenticated, cancellable filter request', async () => {
  const calls = []
  const body = { items: [] }
  const client = new ApiClient('admin', async (url, options) => {
    calls.push({ url, ...options })
    return Response.json(body)
  })
  client.setToken('operator-access')
  const { signal } = new AbortController()
  for (const status of ['all', 'failed', 'settlement_pending', 'submit_unknown']) {
    assert.deepEqual(await client.adminOverviewRecentTasks(status, signal), body)
    assert.equal(calls.at(-1).url, `/api/v1/admin/overview/recent-tasks?status=${status}`)
    assert.equal(calls.at(-1).method, 'GET')
    assert.equal(calls.at(-1).headers.Authorization, 'Bearer operator-access')
    assert.equal(calls.at(-1).signal, signal)
  }
})

test('legacy creator and operator homepages use independent feature views', () => {
  const layout = readFileSync(new URL('../src/layouts/WorkspaceLayout.vue', import.meta.url), 'utf8')
  assert.match(layout, /const userPages[^]*?'概览':[^\n]*modules\/overview\/index\.vue/)
  assert.match(layout, /const adminPages[^]*?'概览':[^\n]*modules\/admin-overview\/index\.vue/)
})

test('aggregate values without a successful run do not become known zero', () => {
  const trend = [{ date: '2026-12-19', calls: 0 }]
  assert.equal(availableHistory({ stats: { trend, generated_at: null } }), null)
  assert.equal(availableHistory({ stats: { trend, generated_at: 'invalid' } }), null)
  assert.equal(totalCalls(availableHistory({ stats: null })?.trend), undefined)
  assert.equal(totalCalls(availableHistory({ stats: { trend, generated_at: '2026-12-19T00:00:00Z' } })?.trend), 0)
  assert.equal(totalCalls([]), undefined)
  assert.equal(totalCalls([{ calls: 2 }, { calls: null }]), undefined)
  assert.equal(totalCalls([{ calls: 2 }, { calls: 3 }]), 5)
  assert.equal(lastCoveredDay('2026-12-18T16:00:00Z'), '2026-12-18')
  assert.equal(lastCoveredDay('2026-12-18T16:00:00.001Z'), '2026-12-19')
  assert.equal(generationSuccessRate([{ succeeded: 3, failed: 1, jobs: 12 }, { succeeded: 2, failed: 2 }]), 62.5)
  assert.equal(generationSuccessRate([{ succeeded: 0, failed: 0, jobs: 10 }]), undefined)
  assert.equal(generationSuccessRate([{ succeeded: 0, failed: 3 }]), 0)
  assert.equal(taskSuccessRate(1, 3), 25)
  assert.equal(taskSuccessRate(0, 0), undefined)
  assert.equal(taskSuccessRate(undefined, 0), undefined)
})

test('finance and resource labels abbreviate large values and distinguish unavailable from zero', () => {
  assert.equal(decimal('-9007199254740993.012300'), '-900719925474.1万')
  assert.equal(decimal('-0.000001'), '-0.000001')
  assert.equal(decimal('120.005'), '120.01')
  assert.equal(decimal('0.000000'), '0')
  assert.equal(decimal(null), '—')
  assert.equal(count(0), '0')
  assert.equal(count(12345), '1.23万')
  assert.equal(count(undefined), '—')
  assert.equal(percent(0), '0%')
  assert.equal(percent(33.333333), '33.33%')
  assert.equal(percent(null), '—')
  assert.equal(percent(120), '—')
  assert.equal(gib(2 ** 30), '1 GiB')
  assert.equal(gib(Math.round(13.026535034179688 * 2 ** 30)), '13.03 GiB')
  assert.equal(gib(123456 * 2 ** 30), '123456 GiB')
  assert.equal(gib(2 ** 29), '0.5 GiB')
  assert.equal(gib(2 ** 10), '0 GiB')
  assert.equal(gib(null), '—')
  assert.equal(pressureLatency(undefined), '—')
  assert.equal(pressureLatency(0), '0 ms')
  assert.equal(pressureLatency(98.12345), '98.12 ms')
  assert.equal(pressureLatency(2480), '2.48 s')
  assert.equal(pressureLatency(33_800), '33.8 s')
  assert.equal(pressureLatency(30_000), '30 s')
  assert.equal(pressureLatency(90_000), '1.5 min')
  assert.equal(pressureTimeoutRate(null), '—')
  assert.equal(pressureTimeoutRate(0), '0%')
  assert.equal(pressureTimeoutRate(0.025), '2.5%')
  assert.equal(pressureTimeoutRate(0.00001), '0%')
  assert.equal(pressureTimeoutRate(0.07), '7%')
  assert.equal(pressureTimeoutRate(1.01), '—')
})

test('AI pressure draws the server-time five-minute window and keeps unknown points as gaps', () => {
  const pressure = aiPressureChart({ ...pressureSample, downstream: { ...pressureSample.downstream, trend: [
    { time: 'invalid', active: 10 }, { time: '2026-12-18T23:59:59Z', active: 10 },
    { time: '2026-12-19T00:05:01Z', requests: 10 }, ...pressureSample.downstream.trend.toReversed(),
  ] } })
  assert.equal(pressure.xAxis.type, 'time')
  assert.equal(pressure.xAxis.max - pressure.xAxis.min, 300_000)
  assert.equal(pressure.xAxis.axisLabel.formatter(pressure.xAxis.max), '08:05:00')
  assert.deepEqual(pressure.series.map(series => [series.name, series.type]), [['下游请求', 'bar'], ['上游请求', 'bar']])
  assert.deepEqual(pressure.series[0].data, pressureSample.downstream.trend.map(point => {
    const timestamp = Date.parse(point.time)
    return { id: String(timestamp), value: [timestamp, point.requests] }
  }))
  assert.equal(aiPressureChart(pressureLegacy), null)
})

test('chart presentation plots only covered data and keeps unknown separate from known zero', () => {
  const days = [
    { date: '2026-12-17', calls: 6, active_users: 0, calls_by_type: { text: 1, image_generation: 2, image_edit: 1, video_generation: 2 }, net_points: '-0.5', charged_points: '0.5', refunded_points: '1', matched_points_usd: '0', matched_upstream_usd: '0.25', verified_difference_usd: '-0.25', coverage_ratio: 0.25 },
    { date: '2026-12-18', calls: 0, calls_by_type: {}, net_points: '0', coverage_ratio: 0 },
    { date: '2026-12-19', calls: 0, active_users: 100, calls_by_type: { image: 3 }, net_points: '0', charged_points: '0', matched_upstream_usd: '99', coverage_ratio: 1 },
  ]
  const covered = day => day < '2026-12-19'
  const activity = activityChart(days, covered, 'calls')
  assert.equal(activity.animationDurationUpdate, 350)
  assert.equal(activity.animationEasingUpdate, 'cubicOut')
  const refreshed = activityChart(days.map(day => ({ ...day, calls: 8 })), covered, 'calls')
  assert.deepEqual(refreshed.series.map(item => item.id), activity.series.map(item => item.id))
  assert.equal(new Set(activity.series.map(item => item.id)).size, activity.series.length)
  assert.deepEqual(activity.series.map(item => item.name), ['文本调用', '图片生成调用', '图片编辑调用', '视频生成调用', '全部调用'])
  assert.deepEqual(activity.series.map(item => item.data), [[1, 0, null], [2, 0, null], [1, 0, null], [2, 0, null], [6, 0, null]])
  assert.equal(activity.series[0].stack, 'calls_by_type')
  assert.equal(activity.series.at(-1).connectNulls, false)
  assert.deepEqual(activityChart(days, covered, 'users').series.map(item => item.data), [[0, null, null]])
  const points = pointsChart(days, covered)
  assert.deepEqual(points.series.map(item => item.data), [[0.5, null, null], [1, null, null], [-0.5, 0, null]])
  const dollars = dollarsChart(days, covered)
  assert.deepEqual(dollars.series.map(item => item.data), [[0, null, null], [0.25, null, null], [-0.25, null, null], [25, 0, null]])
  assert.equal(dollars.series[3].yAxisIndex, 1)
  assert.equal(dollarsChart(days.slice(1, 2).map(day => ({ ...day, coverage_ratio: null })), covered), null)
  assert.equal(activityChart(days, () => false, 'calls'), null)
  const model = { model_id: 'text-a', calls: 4, net_points: '-0.1' }
  assert.equal(rankChart([model], 'failed'), null)
  assert.equal(rankChart([model], 'net_points').series[0].type, 'bar')
  assert.deepEqual(rankChart([model], 'net_points').series[0].data.map(item => item.value), [-0.1])
  assert.equal(rankChart([{ ...model, failed: 0 }], 'failed'), null)
  const pie = rankChart([model, { model_id: 'text-b', calls: 0 }, { model_id: 'text-c', calls: 1 }], 'calls').series[0]
  assert.equal(pie.type, 'pie')
  assert.equal(pie.label.show, false)
  assert.deepEqual(pie.data.map(item => item.value), [4, 1])
  const queue = businessQueueChart({ flow_submitting: 0, flow_running: 8, flow_billing_ready: 2, flow_settling: 4, billing_pending: 3 })
  assert.deepEqual(queue.yAxis.data, ['请求处理中', '已受理', '待确认', '结算中'])
  assert.equal(queue.yAxis.axisLabel.formatter, undefined, 'show only the stage names beside the bars')
  assert.equal(queue.series[0].barMaxWidth, 12)
  assert.equal(queue.tooltip.trigger, 'axis')
  assert.equal(queue.tooltip.axisPointer.type, 'shadow')
  assert.equal(queue.tooltip.axisPointer.axis, 'y')
  assert.equal(queue.series[0].showBackground, false)
  assert.equal(queue.series[0].label.show, false)
  const idleQueue = businessQueueChart({ flow_submitting: 0, flow_running: 0, flow_submit_unknown: 0, flow_billing_ready: 0, flow_settling: 0 })
  assert.equal(idleQueue.xAxis.max, 1, 'keep the axis usable for hover when all counts are zero')
  assert.deepEqual(idleQueue.series[0].data.map(item => item.value), [0, 0, 0, 0])
  assert.deepEqual(queue.series[0].data.map(item => item.value), [0, 8, null, 4])
})

test('overview gradients resolve in both themes without mutating chart options', () => {
  const view = readFileSync(new URL('../src/modules/admin-overview/index.vue', import.meta.url), 'utf8')
  const app = readFileSync(new URL('../src/styles/app.css', import.meta.url), 'utf8')
  const palettes = [view, app].map(source => [...source.matchAll(/--pro-([\w-]+):\s*(#[\da-f]+);/gi)])
  const dark = new Map(palettes.flat().map(([, key, color]) => [key, color]))
  const light = new Map(palettes.flat().reverse().map(([, key, color]) => [key, color]))
  const days = [{ date: '2026-12-21', calls: 30, calls_by_type: { text: 26, image: 4 }, charged_points: '1', refunded_points: '0.5', net_points: '0.5', matched_points_usd: '1', matched_upstream_usd: '0.65', verified_difference_usd: '0.35', coverage_ratio: 1 }]
  const models = [{ model_id: 'first', calls: 0, net_points: '-1' }, { model_id: 'second', calls: 2, net_points: '1' }]
  const calls = activityChart(days, () => true, 'calls')
  const pie = rankChart(models, 'calls').series[0]
  const paints = [
    calls.series[0].itemStyle, calls.series.at(-1).areaStyle,
    pointsChart(days, () => true).series[1].itemStyle, dollarsChart(days, () => true).series[0].itemStyle,
    pie.data[0].itemStyle, rankChart(models, 'net_points').series[0].data[0].itemStyle,
    businessQueueChart({ flow_running: 8 }).series[0].data[1].itemStyle,
  ]
  for (const paint of paints) {
    const before = structuredClone(paint)
    const resolved = [light, dark].map(palette => chartColors(key => palette.get(key) ?? '').style(paint).color)
    for (const fill of resolved) {
      assert.equal(fill.type, 'linear')
      assert.deepEqual(fill.colorStops.map(stop => stop.offset), [0, 1])
      for (const stop of fill.colorStops) assert.match(stop.color, /^#[\da-f]{6}(?:[\da-f]{2})?$/i)
    }
    assert.notDeepEqual(...resolved)
    assert.deepEqual(paint, before)
  }
  assert.equal(rankSwatch(1), `linear-gradient(135deg, ${pie.data[0].itemStyle.color.colorStops.map(stop => stop.color).join(', ')})`)
  assert.equal(new Set(calls.series.map(item => item.color)).size, calls.series.length)
})

test('chart labels use business formatting without converting plotted values to strings', () => {
  const days = [
    { date: '2026-12-17', calls: 12345, net_points: '-99.12345678901234567890', coverage_ratio: 0.07 },
    { date: '2026-12-18', calls: 1, net_points: '12500', coverage_ratio: 1 },
  ]
  const covered = date => date === days[0].date
  const activity = activityChart(days, covered, 'calls')
  assert.deepEqual(activity.series[0].data, [12345, null])
  assert.equal(activity.yAxis.axisLabel.formatter(12345), '1.23万')
  assert.equal(activity.tooltip.valueFormatter(12345), '1.23万')
  const points = pointsChart(days, covered)
  const net = points.series.at(-1)
  assert.deepEqual(net.data, [Number(days[0].net_points), null])
  assert.equal(net.tooltip.valueFormatter(net.data[0], 0), '-99.1234567890123456789')
  assert.equal(net.tooltip.valueFormatter(net.data[1], 1), '—')
  const dollars = dollarsChart(days, covered)
  assert.equal(dollars.yAxis[1].axisLabel.formatter(50), '50%')
  assert.equal(dollars.series[3].data[0], 0.07 * 100)
  assert.equal(dollars.series[3].tooltip.valueFormatter(dollars.series[3].data[0], 0), '7%')
  const pie = rankChart([{ model_id: 'empty', calls: 0 }, { model_id: 'top', calls: 12345 }, { model_id: 'next', calls: 37655 }], 'calls')
  assert.equal(pie.tooltip.formatter({ name: pie.series[0].data[0].name, dataIndex: 0, percent: 24.69 }), '2. top · 1.23万（24.69%）')
  const fineShares = rankChart([{ model_id: 'a', calls: 12345 }, { model_id: 'b', calls: 87655 }], 'calls')
  assert.equal(fineShares.tooltip.formatter({ name: fineShares.series[0].data[0].name, dataIndex: 0, percent: 12.35 }), '1. a · 1.23万（12.35%）')
  const rank = rankChart([{ model_id: 'negative', net_points: '-10050' }], 'net_points')
  assert.equal(rank.xAxis.axisLabel.formatter(-10050), '-1.01万')
  assert.equal(rank.series[0].tooltip.valueFormatter(-10050, 0), '-1.01万')
  const pressure = aiPressureChart(pressureSample)
  assert.match(pressure.tooltip.formatter([{ seriesName: '下游请求', value: [pressure.xAxis.max, 123456] }]), /^08:05:00\n下游请求 12.35万 次$/)
  assert.match(pressure.tooltip.formatter([{ seriesName: '上游请求', value: [pressure.xAxis.max, null] }]), /上游请求 — 次$/)
})

const feature = '../src/modules/admin-overview/'
const chartStub = `data:text/javascript,${encodeURIComponent(`import { h } from ${JSON.stringify(import.meta.resolve('vue'))}; export default { props: ['option', 'label'], render() { return h('chart-stub', { option: this.option, label: this.label }) } }`)}`
const iconStub = `data:text/javascript,${encodeURIComponent(`import { h } from ${JSON.stringify(import.meta.resolve('vue'))}; export default { props: ['modelId'], render() { return h('model-icon', { modelId: this.modelId }) } }`)}`
const flowStub = `data:text/javascript,${encodeURIComponent(`import { h } from ${JSON.stringify(import.meta.resolve('vue'))}; export default { render() { return h('flow-stub') } }`)}`

test('operator view renders independent live data and clears a replaced date range before reading it', async t => {
  const source = readFileSync(new URL('../src/modules/admin-overview/index.vue', import.meta.url), 'utf8')
  assert.match(source, /EChart v-if="queueOption"[^\n]*:label="queueLabel"/)
  const { content } = compileScript(parse(source, { filename: 'index.vue' }).descriptor, { id: 'admin-overview', inlineTemplate: true })
  const specifiers = { vue: import.meta.resolve('vue'), '../../api': new URL('../src/api/client.ts', import.meta.url).href,
    '../../shared/business-time.ts': new URL('../src/shared/business-time.ts', import.meta.url).href,
    './presentation': new URL(`${feature}presentation.ts`, import.meta.url).href, './charts': new URL(`${feature}charts.ts`, import.meta.url).href,
    '../generations/status': new URL('../src/modules/generations/status.ts', import.meta.url).href,
    '../../components/EChart.vue': chartStub, '../../components/ModelIcon.vue': iconStub,
    '../../components/SmoothProgress.vue': chartStub, '../admin-generations/GenerationFlow.vue': flowStub }
  const linked = content.replace(/from ['"]([^'"]+)['"]/g, (original, name) => specifiers[name] ? `from ${JSON.stringify(specifiers[name])}` : original)
  const js = ts.transpileModule(linked, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const { default: component } = await import(`data:text/javascript,${encodeURIComponent(js)}`)
  t.mock.method(console, 'warn', () => {}) // Custom renderer uses simple stand-ins for Ant Design elements.
  const make = (type, text) => ({ type, text, props: {}, children: [] })
  const renderer = createRenderer({
    createElement: make, createText: text => make('#text', text), createComment: () => make('#comment'),
    setElementText: (node, text) => { node.text = text; node.children = [] }, setText: (node, text) => { node.text = text },
    patchProp: (node, name, _, value) => { node.props[name] = value },
    insert: (node, parent, anchor) => {
      if (node.parent) node.parent.children = node.parent.children.filter(child => child !== node)
      node.parent = parent
      parent.children.splice(anchor ? parent.children.indexOf(anchor) : parent.children.length, 0, node)
    },
    remove: node => { node.parent.children = node.parent.children.filter(child => child !== node) },
    parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] ?? null,
  })
  const intervals = [], clearedIntervals = [], visibleListeners = new Set()
  let now = Date.parse('2026-12-19T00:00:00Z')
  t.mock.method(Date, 'now', () => now)
  t.mock.method(globalThis, 'setInterval', (callback, delay) => intervals.push({ callback, delay }))
  t.mock.method(globalThis, 'clearInterval', id => clearedIntervals.push(id))
  let mountedApp
  t.after(() => mountedApp?.unmount())
  for (const [key, value] of Object.entries({ window: globalThis, document: { addEventListener: (_, callback) => visibleListeners.add(callback), removeEventListener: (_, callback) => visibleListeners.delete(callback), visibilityState: 'visible' } })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, key)
    Object.defineProperty(globalThis, key, { value, configurable: true })
    t.after(() => previous ? Object.defineProperty(globalThis, key, previous) : Reflect.deleteProperty(globalThis, key))
  }
  const reads = [], histories = [], pressureReads = []
  const root = make('root')
  const app = renderer.createApp(component, { state: { api: {
    adminOverviewLive: signal => new Promise((resolve, reject) => reads.push({ signal, resolve, reject })),
    adminOverviewHistory: (days, signal) => new Promise((resolve, reject) => histories.push({ days, signal, resolve, reject })),
    adminOverview: () => assert.fail('the homepage should not poll the combined endpoint'),
    adminOverviewAiPressure: signal => new Promise((resolve, reject) => pressureReads.push({ signal, resolve, reject })),
    adminOverviewRecentTasks: () => assert.fail('the homepage should no longer request recent tasks'),
    triggerAdminWorker: async () => ({ status: 'accepted', action: 'run', worker: null }),
    restartAdminWorker: async () => ({ status: 'accepted', action: 'restart', worker: null }),
  } } })
  for (const [name, tag] of Object.entries({ 'a-button': 'button', 'a-space': 'div', 'a-alert': 'aside', 'a-tag': 'span', 'a-popconfirm': 'div' })) {
    app.component(name, { template: `<${tag}><slot /></${tag}>` })
  }
  app.component('a-tooltip', { template: '<tooltip-stub><slot /></tooltip-stub>' })
  app.component('a-segmented', { template: '<segmented-stub />' })
  app.mount(root)
  mountedApp = app
  const collect = node => [node, ...node.children.flatMap(collect)]
  const text = () => collect(root).map(node => node.text).filter(Boolean).join(' ')
  const workerSection = () => collect(root).find(node => node.props['aria-labelledby'] === 'ops-worker')
  const flow = () => collect(root).find(node => node.type === 'flow-stub').props
  const iconIds = () => collect(root).filter(node => node.type === 'model-icon').map(node => node.props.modelId)
  const flush = async () => { await Promise.resolve(); await nextTick() }
  const press = label => collect(root).find(node => node.type === 'button' && collect(node).some(item => item.text === label)).props.onClick()
  const show = (label, mode) => collect(root).find(node => node.type === 'segmented-stub' && node.props['aria-label'] === label).props['onUpdate:value'](mode)
  assert.equal(histories[0].days, 7)
  await flush()
  assert.equal(flow().queue ?? null, null)
  assert.equal(workerSection(), undefined)
  assert.equal(pressureReads.length, 1)
  assert.doesNotMatch(text(), /查看全部任务|刷新数据/)
  assert.match(text(), /正在刷新….*数据时刻.*—/)
  assert.deepEqual(intervals.map(interval => interval.delay), [1_000])
  const tick = (ms = 1_000) => { now += ms; intervals[0].callback() }
  const refreshInterval = () => tick(5_000)
  refreshInterval()
  assert.equal(reads.length, 1, 'polls do not overlap an active overview request')
  assert.equal(pressureReads.length, 1, 'pressure polls do not overlap an active pressure request')
  reads[0].resolve({ stats: null, queue: { reserved: 0, submitting: 0, queued: 2, running: 0, submit_unknown: 1, settlement_pending: 3, submit_unknown_stale: 1, settlement_pending_stale: 2, flow_failed: 0, flow_submit_unknown: 2, billing_awaiting_bill: 0, billing_awaiting_evidence: 8, billing_pending: 4, delivery_review: 5, submit_timeout_24h: 7 }, host: { sampled_at: '2026-12-19T00:00:00Z', memory_percent: 43, disk_percent: 25, disk_used_bytes: 10 * 1024 ** 3, disk_total_bytes: 40 * 1024 ** 3 }, runtime: { worker: { state: 'busy', active: 1, control_available: true, last_error: { code: 'ledger_http_status', occurred_at: '2026-12-19T00:00:00Z' } }, queue_timing: { submit_p95_seconds: 0, submit_samples: 1, available_points: '100.000000', reserved_points: '0.050400', reserved_jobs: 1, observed_pending: 2 }, model_stability: { finished: 8, models: [{ model_id: 'real-id', model_name: 'Example failing model', failed: 2, finished: 8 }] } } })
  pressureReads[0].resolve(pressureSample)
  await flush()
  assert.equal(flow().queue.flow_submit_unknown, 2, 'flow uses the live queue directly')
  assert.equal(flow().queue.flow_failed, 0)
  assert.match(text(), /5 秒后刷新.*数据时刻.*2026-12-19 08:00:05/)
  tick()
  await flush()
  assert.match(text(), /4 秒后刷新/)
  assert.equal(reads.length, 1, 'countdown ticks do not read the API')
  assert.match(text(), /43%/)
  assert.match(text(), /磁盘使用率 25% 已用 10 GiB 总量 40 GiB/)
  const sampleTime = id => collect(collect(root).find(node => node.props['aria-labelledby'] === id)).find(node => node.type === 'time')
  assert.equal(sampleTime('ops-host').props.datetime, '2026-12-19T00:00:00Z')
  assert.equal(sampleTime('ops-pressure').props.datetime, pressureSample.sampled_at)
  assert.doesNotMatch(text(), /最近任务/)
   const queueChart = () => collect(root).find(node => node.type === 'chart-stub' && node.props.label.startsWith('实时生成任务'))
   assert.equal(queueChart().props.label, '实时生成任务：请求处理中 —，已受理 —，待确认 2，结算中 —')
  assert.match(text(), /等上游账单\s+0\s+等计费凭证\s+8\s+待核算\s+—\s+待入账\s+4/)
   assert.match(text(), /本节点 Worker · 正在执行\s+处理任务 — \/ — 计费处理 — \/ —/)
   assert.doesNotMatch(text(), /异常补查/)
  assert.doesNotMatch(text(), /异常待办|提交待确认超 15 分钟|待入账超 30 分钟|等上游账单超 30 分钟|账单金额不一致|查看等上游账单任务/)
  assert.doesNotMatch(text(), /未结束任务|预占阶段|待复核交付/)
  assert.doesNotMatch(text(), /提交超时结束/)
  assert.equal(workerSection(), undefined)
  assert.match(text(), /2026-12-19 08:00:00/)
  assert.doesNotMatch(text(), /本 API 节点后台执行|立即执行|重启 Worker/)
  assert.doesNotMatch(text(), /当前可用|当前预占|已有结果待核账|预占占钱包总额/)
  assert.ok(!collect(root).some(node => node.props.class === 'wallet-reservation-meter'))
  assert.doesNotMatch(text(), /项结算中|创建至提交 P95/)
  assert.doesNotMatch(text(), /模型稳定性|Example failing model/)
  assert.match(text(), /API 压力.*下游并发 6 下游请求 17 上游并发 1 上游请求 4.*每 5 秒请求数/)
  assert.ok(collect(root).some(node => node.type === 'chart-stub' && node.props.option.series[0].name === '下游请求'))
  for (const id of ['ops-queue-help', 'ops-pressure-help']) {
  const button = collect(root).find(node => node.type === 'button' && node.props['aria-describedby'] === id)
    assert.ok(button)
    assert.deepEqual(button.parent.props.trigger, ['hover', 'focus'])
    assert.ok(collect(root).some(node => node.props.id === id && node.text))
  }
  const liveGroup = collect(root).find(node => node.props['aria-labelledby'] === 'ops-live')
  const historyGroup = collect(root).find(node => node.props['aria-labelledby'] === 'ops-history')
  assert.ok(liveGroup.parent.children.indexOf(liveGroup) < historyGroup.parent.children.indexOf(historyGroup))
  assert.ok(collect(liveGroup).some(node => node.type === 'flow-stub'))
  for (const id of ['ops-kpis', 'ops-trend', 'ops-ranking', 'ops-finance']) {
    assert.ok(collect(historyGroup).some(node => node.props.id === id))
  }
  assert.ok(collect(historyGroup).some(node => node.props['aria-label'] === '历史统计日期范围'))
  document.visibilityState = 'hidden'
  for (const callback of visibleListeners) callback()
  refreshInterval()
  await flush()
  assert.match(text(), /自动刷新已暂停/)
  assert.equal(reads.length, 1, 'hidden pages do not poll')
  assert.equal(pressureReads.length, 1, 'hidden pages do not poll pressure')
  document.visibilityState = 'visible'
  for (const callback of visibleListeners) callback()
  assert.equal(reads.length, 2, 'returning to the visible page refreshes live data')
  assert.equal(histories.length, 1, 'the live timer and visibility change never reload history')
  pressureReads[1].reject(new Error('test network error'))
  await flush()
  assert.match(text(), /上次读取.*下游并发 6/)
  assert.match(text(), /采样于.*08:05:00.*刷新失败/)
  press('近 30 天')
  await flush()
  assert.match(queueChart().props.label, /待确认 2/, 'switching the history range does not clear the live queue')
  assert.equal(histories[0].signal.aborted, true)
  assert.equal(histories[1].days, 30)
  assert.equal(reads[1].signal.aborted, false)
  assert.equal(reads.length, 2)
  assert.equal(pressureReads.length, 2, 'date selection does not restart the pressure poll')
  histories[0].resolve({ stats: { generated_at: '2026-12-19T00:00:00Z', trend: [{ date: '2026-12-19', calls: 99998 }] } })
  await flush()
  assert.match(text(), /43%/)
  assert.doesNotMatch(text(), /10万/)
  refreshInterval()
  assert.equal(histories.length, 2, 'live refresh does not reload history')
  pressureReads[2].resolve({ ...pressureLegacy, downstream: { ...pressureLegacy, p95_ms: 2480, timeout_rate: 0, trend: [] } })
  reads[1].resolve({ queue: { flow_submitting: 0, flow_running: 9, flow_submit_unknown: 0, flow_billing_ready: 0, flow_settling: 77, billing_awaiting_bill: 70, billing_awaiting_bill_stale: 15, billing_awaiting_evidence: 5, billing_pending: 2, billing_mismatch: 0, flow_failed: 3, completed_unsettled: 3 }, host: null, runtime: { worker: { state: 'busy', active: 2, lanes: [
    { kind: 'generation_dispatch', state: 'busy', active: 3, heartbeat_at: '2026-12-19T00:00:00Z' },
    { kind: 'delivery_query', state: 'busy', active: 2 },
    { kind: 'delivery_deadline', state: 'busy', active: 1 },
    { kind: 'regular_settlement', state: 'idle', active: 0, last_error: { code: 'worker_task_failed', occurred_at: '2026-12-19T00:00:00Z' } },
    { kind: 'ledger_audit', state: 'busy', active: 5 },
  ], workers: [
    { kind: 'processing', active: 3, capacity: 100 },
    { kind: 'billing', active: 0, capacity: 100 },
    { kind: 'processing_failed', active: 1, capacity: 20 },
    { kind: 'billing_failed', active: 0, capacity: 20 },
  ] } } })
  await flush()
  assert.equal(workerSection(), undefined)
  assert.match(text(), /暂无上下游请求趋势.*下游 P95 2\.48 s 下游超时率 0%/)
  assert.doesNotMatch(text(), /上次读取/)
   assert.equal(queueChart().props.label, '实时生成任务：请求处理中 0，已受理 9，待确认 0，结算中 77')
  assert.match(text(), /等上游账单\s+70\s+等计费凭证\s+5\s+待核算\s+0\s+待入账\s+2/)
   assert.match(text(), /处理任务 3 \/ 100 计费处理 0 \/ 100 任务失败处理 1 \/ 20 计费失败处理 0 \/ 20/)
   assert.doesNotMatch(text(), /异常补查/)
  assert.doesNotMatch(text(), /异常待办|超 30 分钟|账单金额不一致|查看等上游账单任务/)
  assert.equal(flow().queue.flow_running, 9, 'the refreshed active count feeds the diagram')
  assert.equal(flow().queue.flow_failed, 3)
  assert.equal(flow().class, 'live-flow')
  const lastLiveTime = () => collect(root).find(node => node.type === 'time' && node.parent?.parent?.props.class === 'live-clock').props.datetime
  histories[1].resolve({ stats: { generated_at: '2026-12-18T16:00:00Z', trend: [{ date: '2026-12-19', calls: 0 }], models: [], finance: { net_points: '0' } } })
  await flush()
  assert.match(text(), /最近成功批次尚未覆盖所选日期/)
  show('每日使用趋势展示方式', 'list')
  await flush()
  assert.match(text(), /2026-12-19 — 尚未覆盖/)
  show('每日使用趋势展示方式', 'chart')
  press('刷新统计')
  assert.equal(histories[2].days, 30)
  assert.equal(reads.length, 2, 'manual history refresh does not touch live data')
  histories[2].resolve({ stats: {
    generated_at: '2026-12-19T00:00:00Z', trend: [{ date: '2026-12-19', calls: 2, active_users: 99, failed: 8, calls_by_type: { text: 2 } }], finance: {}, models: [],
    model_rankings: { calls: [{ model_id: 'calls', model_name: 'Calls model', calls: 2, failed: 8, net_points: '99' }], failed: [{ model_id: 'fail', model_name: 'Failed model', failed: 1, jobs: 1, succeeded: 0 }] },
  } })
  await flush()
  assert.match(text(), /Calls model/)
  assert.deepEqual(iconIds(), ['calls'])
  const metricButtons = collect(root).filter(node => node.type === 'button').flatMap(collect).map(node => node.text)
  for (const label of ['分类调用', '去重用户', '调用量', '失败数', '净消耗积分']) assert.ok(!metricButtons.includes(label))
  show('模型排行展示方式', 'list')
  show('每日使用趋势展示方式', 'list')
  await flush()
  assert.match(text(), /调用量（次）.*Calls model/)
  assert.doesNotMatch(text(), /Failed model/)
  const headers = id => collect(collect(root).find(node => node.props['aria-labelledby'] === id))
    .filter(node => node.type === 'th' && node.props.scope === 'col').map(node => node.text)
  assert.deepEqual(headers('ops-trend'), ['日期', '调用总量', '文本调用'])
  assert.deepEqual(headers('ops-ranking'), ['名次', '模型', '分类', '调用量（次）'])
  const updatedAt = lastLiveTime()
  refreshInterval()
  reads.at(-1).reject(new Error('live unavailable'))
  await flush()
   assert.equal(lastLiveTime(), updatedAt, 'refresh errors do not advance the displayed data time')
   assert.equal(flow().queue.flow_failed, 3, 'a transport error does not replace the last snapshot')
   refreshInterval()
   reads.at(-1).resolve({ queue: { flow_running: 9, flow_failed: 3 }, host: null,
     queue_snapshot: { sampled_at: '2026-12-19T00:00:00Z', stale: true } })
   await flush()
   assert.match(text(), /上次读取.*任务快照时刻.*刷新暂不可用/)
   assert.equal(flow().stale, true, 'the flow diagram marks stale counts')
   assert.equal(flow().queue.flow_running, 9)
   refreshInterval()
   reads.at(-1).resolve({ queue: null, host: null })
   await flush()
   assert.equal(flow().queue, null)
   assert.equal(queueChart(), undefined)
   assert.match(text(), /快照不可用.*未取得生成任务快照，不能视为 0 单/)
   refreshInterval()
   reads.at(-1).resolve({ queue: { flow_running: 0, flow_failed: 0 }, host: null })
  await flush()
  assert.equal(flow().queue.flow_failed, 0, 'a new zero snapshot replaces the previous failure count')
  assert.equal(flow().class, 'live-flow')
  refreshInterval()
  press('今日')
  app.unmount()
  mountedApp = undefined
  reads.at(-1).resolve({ queue: null, host: null })
  histories[3].resolve({ stats: null })
  pressureReads[3].resolve(pressureSample)
  await flush()
  assert.equal(reads.at(-1).signal.aborted, true)
  assert.equal(histories[3].signal.aborted, true)
  assert.equal(pressureReads[3].signal.aborted, true)
  assert.deepEqual(clearedIntervals, [1])
  assert.equal(visibleListeners.size, 0)
})
