import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { compileScript, parse } from 'vue/compiler-sfc'
import { createRenderer, nextTick } from 'vue'
import { ApiClient } from '../src/api/client.ts'
import { createMockApi } from '../src/api/mock.ts'
import { activityChart, aiPressureChart, businessQueueChart, dollarsChart, pointsChart, rankChart } from '../src/modules/admin-overview/charts.ts'
import { activeTasks, availableHistory, count, decimal, generationSuccessRate, gib, lastCoveredDay, percent, pressureLatency, pressureTimeoutRate, taskSuccessRate, totalCalls } from '../src/modules/admin-overview/presentation.ts'

const pressureSample = {
  scope: 'local_process', sampled_at: '2026-12-19T00:05:00Z', active: { total: 6, text: 4, video: 0 },
  peak: 9, requests: 17, trend: [{ time: '2026-12-19T00:04:45Z', active: 9 }, { time: '2026-12-19T00:04:50Z', active: null }, { time: '2026-12-19T00:04:55Z', active: 0 }],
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

test('live totals exclude stale subsets and do not substitute zero for missing stages', () => {
  const queue = { reserved: 0, submitting: 0, queued: 2, running: 5, submit_unknown: 1, settlement_pending: 3, submit_unknown_stale: 1, settlement_pending_stale: 2 }
  assert.equal(activeTasks(queue), 11)
  assert.equal(activeTasks({ ...queue, running: undefined }), undefined)
  assert.equal(activeTasks(null), undefined)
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
  assert.equal(pressureLatency(2480), '2480 ms')
  assert.equal(pressureLatency(98.12345), '98.12345 ms')
  assert.equal(pressureTimeoutRate(null), '—')
  assert.equal(pressureTimeoutRate(0), '0%')
  assert.equal(pressureTimeoutRate(0.025), '2.5%')
  assert.equal(pressureTimeoutRate(0.00001), '0%')
  assert.equal(pressureTimeoutRate(0.07), '7%')
  assert.equal(pressureTimeoutRate(1.01), '—')
})

test('AI pressure draws the server-time five-minute window and keeps unknown points as gaps', () => {
  const pressure = aiPressureChart({ ...pressureSample, trend: [
    { time: 'invalid', active: 10 }, { time: '2026-12-18T23:59:59Z', active: 10 },
    { time: '2026-12-19T00:05:01Z', active: 10 }, ...pressureSample.trend.toReversed(),
  ] })
  assert.equal(pressure.xAxis.type, 'time')
  assert.equal(pressure.xAxis.max - pressure.xAxis.min, 300_000)
  assert.equal(pressure.xAxis.axisLabel.formatter(pressure.xAxis.max), '08:05:00')
  assert.equal(pressure.series[0].type, 'line')
  assert.equal(pressure.series[0].connectNulls, false)
  assert.deepEqual(pressure.series[0].data, pressureSample.trend.map(point => [Date.parse(point.time), point.active]))
  assert.equal(aiPressureChart({ ...pressureSample, trend: [] }), null)
  assert.equal(aiPressureChart({ ...pressureSample, trend: [{ time: pressureSample.sampled_at }] }), null)
})

test('chart presentation plots only covered data and keeps unknown separate from known zero', () => {
  const days = [
    { date: '2026-12-17', calls: 6, active_users: 0, calls_by_type: { text: 1, image_generation: 2, image_edit: 1, video_generation: 2 }, net_points: '-0.5', charged_points: '0.5', refunded_points: '1', matched_points_usd: '0', matched_upstream_usd: '0.25', verified_difference_usd: '-0.25', coverage_ratio: 0.25 },
    { date: '2026-12-18', calls: 0, calls_by_type: {}, net_points: '0', coverage_ratio: 0 },
    { date: '2026-12-19', calls: 0, active_users: 100, calls_by_type: { image: 3 }, net_points: '0', charged_points: '0', matched_upstream_usd: '99', coverage_ratio: 1 },
  ]
  const covered = day => day < '2026-12-19'
  const activity = activityChart(days, covered, 'calls')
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
  assert.deepEqual(businessQueueChart({ queued: 0, running: 8 }).series[0].data.map(item => item.value), [null, null, 0, 8, null, null])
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
  assert.equal(pie.tooltip.formatter({ name: pie.series[0].data[0].name, dataIndex: 0, percent: 24.69 }), '2. top\n1.23万（24.69%）')
  const fineShares = rankChart([{ model_id: 'a', calls: 12345 }, { model_id: 'b', calls: 87655 }], 'calls')
  assert.equal(fineShares.tooltip.formatter({ name: fineShares.series[0].data[0].name, dataIndex: 0, percent: 12.35 }), '1. a\n1.23万（12.35%）')
  const rank = rankChart([{ model_id: 'negative', net_points: '-10050' }], 'net_points')
  assert.equal(rank.xAxis.axisLabel.formatter(-10050), '-1.01万')
  assert.equal(rank.series[0].tooltip.valueFormatter(-10050, 0), '-1.01万')
  const pressure = aiPressureChart(pressureSample)
  assert.match(pressure.tooltip.formatter([{ value: [pressure.xAxis.max, 123456] }]), /^08:05:00\n5 秒峰值 12.35万$/)
  assert.match(pressure.tooltip.formatter([{ value: [pressure.xAxis.max, null] }]), /峰值 —$/)
})

const feature = '../src/modules/admin-overview/'
const chartStub = `data:text/javascript,${encodeURIComponent(`import { h } from ${JSON.stringify(import.meta.resolve('vue'))}; export default { props: ['option', 'label'], render() { return h('chart-stub', { option: this.option, label: this.label }) } }`)}`
const iconStub = `data:text/javascript,${encodeURIComponent(`import { h } from ${JSON.stringify(import.meta.resolve('vue'))}; export default { props: ['modelId'], render() { return h('model-icon', { modelId: this.modelId }) } }`)}`

test('operator view renders independent live data and clears a replaced date range before reading it', async t => {
  const source = readFileSync(new URL('../src/modules/admin-overview/index.vue', import.meta.url), 'utf8')
  assert.match(source, /EChart v-if="queueOption"[^\n]*实时业务队列/)
  const { content } = compileScript(parse(source, { filename: 'index.vue' }).descriptor, { id: 'admin-overview', inlineTemplate: true })
  const specifiers = { vue: import.meta.resolve('vue'), '../../api': new URL('../src/api/client.ts', import.meta.url).href,
    '../../shared/business-time.ts': new URL('../src/shared/business-time.ts', import.meta.url).href,
    './presentation': new URL(`${feature}presentation.ts`, import.meta.url).href, './charts': new URL(`${feature}charts.ts`, import.meta.url).href,
    '../generations/status': new URL('../src/modules/generations/status.ts', import.meta.url).href,
    '../../components/EChart.vue': chartStub, '../../components/ModelIcon.vue': iconStub }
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
  const intervals = [], clearedIntervals = []
  t.mock.method(globalThis, 'setInterval', (callback, delay) => intervals.push({ callback, delay }))
  t.mock.method(globalThis, 'clearInterval', id => clearedIntervals.push(id))
  let mountedApp
  t.after(() => mountedApp?.unmount())
  for (const [key, value] of Object.entries({ window: globalThis, document: { addEventListener() {}, removeEventListener() {}, visibilityState: 'visible' } })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, key)
    Object.defineProperty(globalThis, key, { value, configurable: true })
    t.after(() => previous ? Object.defineProperty(globalThis, key, previous) : Reflect.deleteProperty(globalThis, key))
  }
  const reads = [], pressureReads = []
  const root = make('root')
  const app = renderer.createApp(component, { state: { api: {
    adminOverview: (days, signal) => new Promise(resolve => reads.push({ days, signal, resolve })),
    adminOverviewAiPressure: signal => new Promise((resolve, reject) => pressureReads.push({ signal, resolve, reject })),
    adminOverviewRecentTasks: () => assert.fail('the homepage should no longer request recent tasks'),
    triggerAdminWorker: async () => ({ status: 'accepted', action: 'run', worker: null }),
    restartAdminWorker: async () => ({ status: 'accepted', action: 'restart', worker: null }),
  } } })
  for (const [name, tag] of Object.entries({ 'a-button': 'button', 'a-space': 'div', 'a-alert': 'aside', 'a-tag': 'span', 'a-popconfirm': 'div' })) {
    app.component(name, { template: `<${tag}><slot /></${tag}>` })
  }
  app.component('a-tooltip', { template: '<tooltip-stub><slot /></tooltip-stub>' })
  app.mount(root)
  mountedApp = app
  const collect = node => [node, ...node.children.flatMap(collect)]
  const text = () => collect(root).map(node => node.text).filter(Boolean).join(' ')
  const iconIds = () => collect(root).filter(node => node.type === 'model-icon').map(node => node.props.modelId)
  const flush = async () => { await Promise.resolve(); await nextTick() }
  const press = label => collect(root).find(node => node.type === 'button' && collect(node).some(item => item.text === label)).props.onClick()
  assert.equal(reads[0].days, 7)
  assert.equal(pressureReads.length, 1)
  assert.deepEqual(intervals.map(interval => interval.delay), [5_000, 5_000])
  const [{ callback: refreshInterval }, { callback: refreshPressure }] = intervals
  refreshInterval()
  refreshInterval()
  refreshPressure()
  assert.equal(reads.length, 1, 'polls do not overlap an active overview request')
  assert.equal(pressureReads.length, 1, 'pressure polls do not overlap an active pressure request')
  reads[0].resolve({ stats: null, queue: { reserved: 0, submitting: 0, queued: 2, running: 0, submit_unknown: 1, settlement_pending: 3, submit_unknown_stale: 1, settlement_pending_stale: 2 }, host: { sampled_at: '2026-12-19T00:00:00Z', memory_percent: 43, disk_percent: 25, disk_used_bytes: 10 * 1024 ** 3, disk_total_bytes: 40 * 1024 ** 3 }, runtime: { worker: { state: 'busy', active: 1, control_available: true, last_error: { code: 'ledger_http_status', occurred_at: '2026-12-19T00:00:00Z' } }, queue_timing: { submit_p95_seconds: 0, submit_samples: 1, available_points: '100.000000', reserved_points: '0.050400', reserved_jobs: 1, observed_pending: 2 }, model_stability: { finished: 8, models: [{ model_id: 'real-id', model_name: 'Example failing model', failed: 2, finished: 8 }] } } })
  pressureReads[0].resolve(pressureSample)
  await flush()
  assert.match(text(), /43%/)
  assert.match(text(), /磁盘使用率 25% 已用 10 GiB \/ 总量 40 GiB/)
  assert.doesNotMatch(text(), /最近任务/)
  assert.match(text(), /未结束任务\s+6/)
  assert.match(text(), /排队中\s+2/)
  assert.match(text(), /处理中\s+0/)
  assert.match(text(), /提交超时（15 分钟）\s+1/)
  assert.match(text(), /结算超时（30 分钟）\s+2/)
  assert.match(text(), /活跃对账循环\s+1\s+个/)
  assert.match(text(), /最近错误：.*上游账单接口返回异常状态/)
  assert.match(text(), /2026-12-19 08:00:00/)
  assert.ok(collect(root).some(node => node.type === 'button' && collect(node).some(child => child.text === '立即执行') && node.props.disabled !== true))
  assert.doesNotMatch(text(), /当前可用|当前预占|已有结果待核账|预占占钱包总额/)
  assert.ok(!collect(root).some(node => node.props.class === 'wallet-reservation-meter'))
  assert.doesNotMatch(text(), /项待结算|创建至提交 P95/)
  assert.doesNotMatch(text(), /模型稳定性|Example failing model/)
  assert.match(text(), /AI 接口压力.*并发总数 6 文本 4 图片 — 视频 0.*峰值\s+9.*发起请求 17 P95 延迟 — 超时率 —/)
  assert.ok(collect(root).some(node => node.type === 'chart-stub' && node.props.option.series[0].name === '5 秒并发峰值'))
  for (const id of ['ops-queue-help', 'ops-pressure-help']) {
    const button = collect(root).find(node => node.type === 'button' && node.props['aria-describedby'] === id)
    assert.ok(button)
    assert.deepEqual(button.parent.props.trigger, ['hover', 'focus'])
    assert.ok(collect(root).some(node => node.props.id === id && node.text))
  }
  document.visibilityState = 'hidden'
  refreshInterval()
  refreshPressure()
  assert.equal(reads.length, 1, 'hidden pages do not poll')
  assert.equal(pressureReads.length, 1, 'hidden pages do not poll pressure')
  document.visibilityState = 'visible'
  refreshPressure()
  assert.equal(reads.length, 1, 'polling pressure does not requery the overview')
  pressureReads[1].reject(new Error('test network error'))
  await flush()
  assert.match(text(), /上次读取.*并发总数 6/)
  refreshPressure()
  refreshInterval()
  press('近 30 天')
  assert.equal(reads[1].signal.aborted, true)
  assert.equal(reads[2].days, 30)
  assert.equal(pressureReads.length, 3, 'date selection does not restart the pressure poll')
  assert.equal(pressureReads[2].signal.aborted, false)
  pressureReads[2].resolve({ ...pressureSample, p95_ms: 2480, timeout_rate: 0, trend: [] })
  reads[1].resolve({ stats: null, queue: null, host: { memory_percent: 92 } })
  await flush()
  assert.doesNotMatch(text(), /43%|92%/)
  assert.match(text(), /暂无有效并发趋势.*P95 延迟 2480 ms 超时率 0%/)
  assert.doesNotMatch(text(), /上次读取/)
  reads[2].resolve({ stats: { generated_at: '2026-12-18T16:00:00Z', trend: [{ date: '2026-12-19', calls: 0 }], models: [], finance: { net_points: '0' } }, queue: null, host: null })
  await flush()
  assert.match(text(), /最近成功批次尚未覆盖所选日期/)
  assert.match(text(), /2026-12-19 — 尚未覆盖/)
  refreshInterval()
  reads[3].resolve({ stats: {
    generated_at: '2026-12-19T00:00:00Z', trend: [{ date: '2026-12-19', calls: 2 }], finance: {}, models: [],
    model_rankings: { calls: [{ model_id: 'calls', model_name: 'Calls model', calls: 2 }], failed: [{ model_id: 'fail', model_name: 'Failed model', failed: 1, jobs: 1, succeeded: 0 }] },
  }, queue: null, host: null })
  await flush()
  assert.match(text(), /Calls model/)
  assert.deepEqual(iconIds(), ['calls', 'calls'])
  press('去重用户')
  press('失败数')
  await flush()
  assert.match(text(), /暂无可用的去重用户统计/)
  assert.match(text(), /Failed model.*0%/)
  assert.doesNotMatch(text(), /Calls model/)
  press('净消耗积分')
  await flush()
  assert.match(text(), /服务端尚未提供此排行指标/)
  refreshInterval()
  refreshPressure()
  app.unmount()
  mountedApp = undefined
  reads[4].resolve({ stats: null, queue: null, host: null })
  pressureReads[3].resolve(pressureSample)
  await flush()
  assert.equal(reads[4].signal.aborted, true)
  assert.equal(pressureReads[3].signal.aborted, true)
  assert.deepEqual(clearedIntervals, [1, 2])
})
