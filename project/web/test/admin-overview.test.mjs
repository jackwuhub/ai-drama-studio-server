import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { compileScript, parse } from 'vue/compiler-sfc'
import { createRenderer, nextTick } from 'vue'
import { ApiClient } from '../src/api/client.ts'
import { activityChart, businessQueueChart, dollarsChart, pointsChart, rankChart } from '../src/modules/admin-overview/charts.ts'
import { activeTasks, availableHistory, count, decimal, generationSuccessRate, gib, lastCoveredDay, percent, taskSuccessRate, totalCalls } from '../src/modules/admin-overview/presentation.ts'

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

test('finance and resource formatting preserves exact decimals and distinguishes unavailable from zero', () => {
  assert.equal(decimal('-9007199254740993.012300'), '-9,007,199,254,740,993.0123')
  assert.equal(decimal('0.000000'), '0')
  assert.equal(decimal(null), '—')
  assert.equal(count(0), '0')
  assert.equal(count(undefined), '—')
  assert.equal(percent(0), '0%')
  assert.equal(percent(null), '—')
  assert.equal(percent(120), '—')
  assert.equal(gib(2 ** 30), '1 GiB')
  assert.equal(gib(null), '—')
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

const feature = '../src/modules/admin-overview/'
const chartStub = `data:text/javascript,${encodeURIComponent('export default { render() { return null } }')}`
const iconStub = `data:text/javascript,${encodeURIComponent(`import { h } from ${JSON.stringify(import.meta.resolve('vue'))}; export default { props: ['modelId'], render() { return h('model-icon', { modelId: this.modelId }) } }`)}`

test('operator view renders independent live data and clears a replaced date range before reading it', async t => {
  const source = readFileSync(new URL('../src/modules/admin-overview/index.vue', import.meta.url), 'utf8')
  assert.match(source, /EChart v-if="queueOption"[^\n]*实时业务队列/)
  assert.match(source, /wallet-reservation-meter/)
  const { content } = compileScript(parse(source, { filename: 'index.vue' }).descriptor, { id: 'admin-overview', inlineTemplate: true })
  const specifiers = { vue: import.meta.resolve('vue'), '../../api': new URL('../src/api/client.ts', import.meta.url).href,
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
  let refreshInterval, refreshDelay
  t.mock.method(globalThis, 'setInterval', (callback, delay) => { refreshInterval = callback; refreshDelay = delay; return 1 })
  t.mock.method(globalThis, 'clearInterval', () => {})
  let mountedApp
  t.after(() => mountedApp?.unmount())
  for (const [key, value] of Object.entries({ window: globalThis, document: { addEventListener() {}, removeEventListener() {}, visibilityState: 'visible' } })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, key)
    Object.defineProperty(globalThis, key, { value, configurable: true })
    t.after(() => previous ? Object.defineProperty(globalThis, key, previous) : Reflect.deleteProperty(globalThis, key))
  }
  const reads = []
  const taskReads = []
  const drilldowns = []
  const root = make('root')
  const app = renderer.createApp(component, { state: { openModelFailureTasks: (...args) => drilldowns.push(args), api: {
    adminOverview: (days, signal) => new Promise(resolve => reads.push({ days, signal, resolve })),
    adminOverviewRecentTasks: (status, signal) => new Promise(resolve => taskReads.push({ status, signal, resolve })),
    triggerAdminWorker: async () => ({ status: 'accepted', action: 'run', worker: null }),
    restartAdminWorker: async () => ({ status: 'accepted', action: 'restart', worker: null }),
  } } })
  for (const [name, tag] of Object.entries({ 'a-button': 'button', 'a-space': 'div', 'a-alert': 'aside', 'a-tag': 'span', 'a-popconfirm': 'div' })) {
    app.component(name, { template: `<${tag}><slot /></${tag}>` })
  }
  app.mount(root)
  mountedApp = app
  const collect = node => [node, ...node.children.flatMap(collect)]
  const text = () => collect(root).map(node => node.text).filter(Boolean).join(' ')
  const iconIds = () => collect(root).filter(node => node.type === 'model-icon').map(node => node.props.modelId)
  const flush = async () => { await Promise.resolve(); await nextTick() }
  const press = label => collect(root).find(node => node.type === 'button' && collect(node).some(item => item.text === label)).props.onClick()
  assert.equal(reads[0].days, 7)
  assert.equal(taskReads[0].status, 'all')
  assert.equal(refreshDelay, 5_000)
  refreshInterval()
  refreshInterval()
  assert.equal(reads.length, 1, 'polls do not overlap an active overview request')
  assert.equal(taskReads.length, 1, 'polls do not overlap an active tasks request')
  const from = '2026-12-18T00:00:00Z', to = '2026-12-19T00:00:00Z'
  reads[0].resolve({ stats: null, queue: { reserved: 0, submitting: 0, queued: 2, running: 0, submit_unknown: 1, settlement_pending: 3, submit_unknown_stale: 1, settlement_pending_stale: 2 }, host: { sampled_at: '2026-12-19T00:00:00Z', memory_percent: 43 }, runtime: { worker: { state: 'busy', active: 1, control_available: true, last_error: { code: 'ledger_http_status', occurred_at: '2026-12-19T00:00:00Z' } }, queue_timing: { submit_p95_seconds: 0, submit_samples: 1, available_points: '100.000000', reserved_points: '0.050400', reserved_jobs: 1, observed_pending: 2 }, model_stability: { from, to, finished: 8, models: [{ model_id: 'real-id', model_name: 'Example failing model', failed: 2, finished: 8 }] } } })
  await flush()
  assert.match(text(), /43%/)
  assert.match(text(), /未结束任务\s+6/)
  assert.match(text(), /排队中\s+2/)
  assert.match(text(), /处理中\s+0/)
  assert.match(text(), /提交超时（15 分钟）\s+1/)
  assert.match(text(), /结算超时（30 分钟）\s+2/)
   assert.match(text(), /活跃对账循环\s+1\s+个/)
  assert.match(text(), /最近错误：.*上游账单接口返回异常状态/)
   assert.ok(collect(root).some(node => node.type === 'button' && collect(node).some(child => child.text === '立即执行') && node.props.disabled !== true))
   assert.match(text(), /当前可用 100 积分 · 当前预占 0\.0504 积分（1 项任务）· 已有结果待核账 2 笔/)
   assert.match(text(), /预占占钱包总额 0\.05% · 仅表示真实积分预占，不是任务进度/)
   assert.doesNotMatch(text(), /项待结算|创建至提交 P95/)
  assert.match(text(), /模型稳定性.*Example failing model.*2 \/ 8.*成功率 75%/)
  assert.deepEqual(iconIds(), ['real-id'])
  press('Example failing model')
  assert.deepEqual(drilldowns, [['real-id', from, to]])
  press('失败')
  assert.equal(taskReads[0].signal.aborted, true)
  assert.equal(taskReads[1].status, 'failed')
  taskReads[0].resolve({ items: [{ id: 'old', model_name: 'Old model' }] })
  taskReads[1].resolve({ items: [{ id: 'latest', model_id: 'latest-model-id', model_name: 'Latest model', status: 'running', settlement_status: 'awaiting_bill', reserved_points: '0.050400', prepaid_points: '0.050400' }, { id: 'no-model', status: 'submit_unknown', settlement_status: 'response_incomplete' }] })
  await flush()
  assert.match(text(), /Latest model.*结果已返回·待核账.*0\.0504 0\.0504/)
  assert.match(text(), /响应不完整·待核对上游记录.*已有上游请求编号，但没有完整结果/)
  assert.doesNotMatch(text(), /运行中/)
  assert.doesNotMatch(text(), /Old model/)
  assert.deepEqual(iconIds(), ['real-id', 'latest-model-id'])
  document.visibilityState = 'hidden'
  refreshInterval()
  assert.equal(reads.length, 1, 'hidden pages do not poll')
  document.visibilityState = 'visible'
  refreshInterval()
  press('近 30 天')
  assert.equal(reads[1].signal.aborted, true)
  assert.equal(reads[2].days, 30)
  assert.equal(taskReads[2].signal.aborted, false)
  reads[1].resolve({ stats: null, queue: null, host: { memory_percent: 92 } })
  await flush()
  assert.doesNotMatch(text(), /43%|92%/)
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
  assert.deepEqual(iconIds(), ['calls', 'calls', 'latest-model-id'])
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
  app.unmount()
  mountedApp = undefined
  reads[4].resolve({ stats: null, queue: null, host: null })
  taskReads[2].resolve({ items: [] })
  await flush()
  assert.equal(reads[4].signal.aborted, true)
  assert.equal(taskReads[2].signal.aborted, true)
})
