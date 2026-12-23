import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer, h, nextTick, shallowRef } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { renderToString } from 'vue/server-renderer'
import { loadWorkspace } from './fixtures/load-workspace.mjs'
import { readDetailTab } from '../src/workspace/detail-tab.ts'

const useWorkspace = await loadWorkspace()

test('detail links only accept known types and identifiers in the correct workspace', () => {
  assert.deepEqual(readDetailTab('#detail/task/task-1', false), { kind: 'task', id: 'task-1' })
  assert.deepEqual(readDetailTab('#detail/key/key-1', false), { kind: 'key', id: 'key-1' })
  assert.deepEqual(readDetailTab('#detail/consumption/key-1/offering-2', false), { kind: 'consumption', id: 'key-1', offering: 'offering-2' })
  assert.equal(readDetailTab('#detail/task/task-1', true), undefined)
  assert.equal(readDetailTab('#detail/user/user-1', false), undefined)
  assert.equal(readDetailTab('#detail/consumption/key-1', false), undefined)
  assert.equal(readDetailTab('#detail/key/%2fetc', false), undefined)
  assert.equal(readDetailTab('#detail/task/task-1/extra', false), undefined)
})

test('referral details open a new tab without navigating away from the canvas', async () => {
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  const previousDocument = globalThis.document
  const previousWindow = globalThis.window
  globalThis.document = { addEventListener() {}, removeEventListener() {} }
  const opened = []
  globalThis.window = { location: { href: 'https://ops.example/admin/' }, open(...args) { opened.push(args) }, setInterval() {}, clearInterval() {} }
  let state
  const app = renderer.createApp({ setup() { state = useWorkspace('admin'); return () => null } })
  try {
    app.mount({})
    await nextTick()
    state.profile.value = { id: 'operator' }
    state.currentTab.value = '邀请关系'
    state.openReferralUser('downstream-id')
    assert.deepEqual(opened, [['https://ops.example/admin/#detail/user/downstream-id', '_blank', 'noopener,noreferrer']])
    assert.equal(state.currentTab.value, '邀请关系')
    assert.equal(state.selectedUser.value, null)
  } finally {
    app.unmount()
    globalThis.document = previousDocument
    globalThis.window = previousWindow
  }
})

test('a refreshed referral detail tab uses the authenticated operator to load the exact user', { timeout: 2000 }, async () => {
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  const previousDocument = globalThis.document, previousWindow = globalThis.window
  globalThis.document = { addEventListener() {}, removeEventListener() {} }
  globalThis.window = { location: { hash: '#detail/user/downstream-id' }, setInterval() {}, clearInterval() {} }
  let state, finish
  const loaded = new Promise(resolve => { finish = resolve })
  const app = renderer.createApp({ setup() {
    state = useWorkspace('admin')
    state.api.me = async () => ({ id: 'operator' })
    state.api.adminUsers = async () => ({ items: [] })
    state.api.adminUser = async id => ({ id, username: 'invited-user' })
    state.api.adminUserActivations = async id => { assert.equal(id, 'downstream-id'); return { items: [] } }
    state.api.adminRecharges = async () => { finish(); return { items: [] } }
    return () => null
  } })
  try {
    app.mount({})
    await loaded
    assert.equal(state.currentTab.value, '用户管理')
    assert.equal(state.selectedUser.value?.id, 'downstream-id')
  } finally {
    app.unmount()
    globalThis.document = previousDocument
    globalThis.window = previousWindow
  }
})

test('recharge and referral queries keep the last good cursor after a failed search and drop cleared dates on success', async () => {
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  const previousDocument = globalThis.document
  const previousWindow = globalThis.window
  globalThis.document = { addEventListener() {}, removeEventListener() {} }
  globalThis.window = { setInterval() {}, clearInterval() {} }
  let state
  const app = renderer.createApp({ setup() { state = useWorkspace('admin'); return () => null } })
  try {
    app.mount({})
    await nextTick()
    state.profile.value = { id: 'operator' }
    for (const [apiMethod, draft, query, next, rows] of [
      ['adminRecharges', 'rechargeFilters', 'applyRechargeFilters', 'nextRecharges', 'rechargeRows'],
      ['adminReferrals', 'adminReferralFilters', 'queryAdminReferrals', 'nextAdminReferrals', 'adminReferrals'],
    ]) {
      const calls = []
      const from = '2026-12-15T10:00:00'
      let fail = false
      state.api[apiMethod] = async (filters, cursor = '') => {
        calls.push([filters.from, cursor])
        if (fail) throw new Error('request failed')
        return { items: [{ id: cursor || 'first' }], next_cursor: cursor ? '' : 'next' }
      }
      state[draft].value.from = from
      await state[query]()
      state[draft].value.from = ''
      fail = true
      await state[query]()
      assert.deepEqual(state[rows].value.map(row => row.id), ['first'])
      fail = false
      await state[next]()
      assert.deepEqual(calls.at(-1), [from, 'next'])
      await state[query]()
      assert.deepEqual(calls.at(-1), ['', ''])
      assert.deepEqual(state[rows].value.map(row => row.id), ['first'])
      await state[next]()
      assert.deepEqual(calls.at(-1), ['', 'next'])
    }
  } finally {
    app.unmount()
    globalThis.document = previousDocument
    globalThis.window = previousWindow
  }
})

test('delivery and billing are independent and every failure route ends at the same node', () => {
  const flow = readFileSync(new URL('../src/modules/admin-generations/GenerationFlow.vue', import.meta.url), 'utf8')
  assert.doesNotMatch(flow, /(?:label:|caption: \{ text:)\s*['"](?:上游明确失败|提交超时|超时关闭)/)
  for (const edge of ['start-direct', 'submit-direct', 'review-result', 'review-failed', 'async-handoff', 'settling-settled']) {
    assert.match(flow, new RegExp(`id: '${edge}'`))
  }
  assert.equal([...flow.matchAll(/id: 'failed', label:/g)].length, 1)
  const list = readFileSync(new URL('../src/modules/admin-generations/index.vue', import.meta.url), 'utf8')
  assert.match(list, /v-model:value="state\.adminGenerationFilters\.status"/)
  assert.doesNotMatch(list, /@select="state\.selectAdminGenerationStatus"/)
  assert.doesNotMatch(list, /仅看待复核|v-model:checked="state\.adminGenerationFilters\.needs_review"/)
})

test('compact flow aligns processing with submission and separates the result and failure paths', () => {
  const flow = readFileSync(new URL('../src/modules/admin-generations/GenerationFlow.vue', import.meta.url), 'utf8')
  assert.match(flow, /id: 'running'[^\n]+compact: \[268, 29\]/)
  assert.match(flow, /id: 'submit-direct'[^\n]+compact: 'M169 29 H255'/)
  assert.match(flow, /id: 'run-result'[^\n]+Q300 29 300 37 V152/)
  assert.match(flow, /id: 'queue-failed'[^\n]+H304 M296 102 H171/)
})

test('shared delivery and billing vocabulary does not equate billing with result delivery', async () => {
  const { taskDeliveryProgressLabel, settlementStatusOptions, taskSettlementLabel, taskSettlementReason } = await import('../src/modules/generations/status.ts')
  assert.equal(taskDeliveryProgressLabel({ status: 'running', delivery_status: 'pending' }), '处理中')
  assert.equal(taskDeliveryProgressLabel({ status: 'submit_unknown', delivery_status: 'unconfirmed' }), '提交待确认')
  assert.equal(taskDeliveryProgressLabel({ status: 'settlement_pending', delivery_status: 'delivered' }), '已完成')
  assert.equal(taskDeliveryProgressLabel({ status: 'running', delivery_status: 'pending', progress: { stage: 'processing' } }), '处理中')
  assert.equal(taskDeliveryProgressLabel({ status: 'expired', delivery_status: 'closed' }), '已关闭，未交付')
  assert.equal(taskSettlementLabel({ settlement_status: 'awaiting_evidence' }), '结算中')
  assert.equal(taskSettlementLabel({ settlement_status: 'response_incomplete' }), '结算中')
  assert.equal(taskSettlementLabel({ settlement_status: 'awaiting_bill' }), '结算中')
  assert.equal(taskSettlementReason('awaiting_bill'), '等待上游账单')
  assert.equal(taskSettlementLabel({ status: 'failed', settlement_status: 'failed' }), '已结束')
  assert.match(taskSettlementReason('failed'), /上游费用未核实/)
  assert.deepEqual(settlementStatusOptions.map(({ label }) => label), ['全部账务状态', '结算中', '已结算', '已结束'])
})

async function loadFlow() {
  const url = new URL('../src/modules/admin-generations/GenerationFlow.vue', import.meta.url)
  const { descriptor } = parse(readFileSync(url, 'utf8'), { filename: 'GenerationFlow.vue' })
  const { content } = compileScript(descriptor, { id: 'generation-flow', inlineTemplate: true })
  const linked = content.replace(/from ['"]([^'"]+)['"]/g, (_, name) => {
    const specifier = name === 'vue' ? import.meta.resolve(name) : new URL(name.endsWith('.ts') ? name : `${name}.ts`, url).href
    return `from ${JSON.stringify(specifier)}`
  })
  const js = ts.transpileModule(linked, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  return (await import(`data:text/javascript,${encodeURIComponent(js)}`)).default
}

test('platform queue diagram shares the queued and attributed recent failure counters', async () => {
  const component = await loadFlow()
  const html = await renderToString(h(component, { queue: { platform_queued: 11, flow_failed: 1, flow_failed_from_platform_queued: 1 } }))
  assert.equal([...html.matchAll(/aria-label="平台排队：11"/g)].length, 2)
  for (const edge of ['start-direct', 'start-queue', 'queue-submit', 'queue-failed']) {
    const branches = [...html.matchAll(new RegExp(`<g data-edge="${edge}"[^>]*>.*?</g>`, 'gs'))]
    assert.equal(branches.length, 2)
    for (const [group] of branches) assert.equal(group.includes('class="branch-light"'), edge === 'queue-submit' || edge === 'queue-failed')
  }
  const viewBoxes = markup => [...markup.matchAll(/<svg class="flow-(?:wide|compact)" viewBox="([^"]+)"/g)].map(match => match[1])
  assert.equal(viewBoxes(html).length, 2)
  for (const queue of [undefined, null, { flow_failed: 0 }, { platform_queued: 0 }]) {
    const initial = await renderToString(h(component, { queue }))
    assert.deepEqual(viewBoxes(initial), viewBoxes(html))
    assert.equal([...initial.matchAll(/data-edge="queue-failed"/g)].length, 2)
    const count = queue?.platform_queued === 0 ? '0' : '—'
    assert.equal([...initial.matchAll(new RegExp(`aria-label="平台排队：${count}"`, 'g'))].length, 2)
  }
  assert.match(html, /d="M182 -59 H401 Q409 -59 409 -51 V27 M409 35 V69"/)
})

test('both flow layouts show activity and attributed failure lights without a direct-posting line', async () => {
  const component = await loadFlow()
  for (const props of [{}, { queue: null }, { queue: {} }]) {
    const empty = await renderToString(h(component, props))
    assert.equal([...empty.matchAll(/class="node-count"[^>]*>0</g)].length, 8)
    assert.doesNotMatch(empty, /branch-light/)
  }
  const markup = await renderToString(h(component, { queue: { flow_submitting: 1, flow_running: 0, flow_settling: 4, flow_billing_ready: 2 } }))
  assert.doesNotMatch(markup, /等待计费|data-node="billing_worker"/)
  assert.match(markup, /<h3>任务流转<\/h3>/)
  assert.match(markup, /当前任务数 · 每 5 秒刷新/)
  assert.doesNotMatch(markup, /模拟测试|<button\b|<dialog\b/)
  const layouts = [...markup.matchAll(/<svg class="flow-(?:wide|compact)"[^>]*>(.*?)<\/svg>/gs)].map(match => match[1])
  assert.equal(layouts.length, 2)
  for (const layout of layouts) {
    const groups = new Map([...layout.matchAll(/<g data-node="([^"]+)"([^>]*)>(.*?)<\/g>/gs)].map(([, id, attrs, content]) => {
      assert.match(attrs, /tabindex="0"/)
      const descriptionId = attrs.match(/aria-describedby="([^"]+)"/)?.[1]
      assert.ok(descriptionId)
      assert.ok(content.includes(`<desc id="${descriptionId}">`))
      assert.match(content, /<desc[^>]*>[^<]+<\/desc>/)
      return [id, content]
    }))
     assert.equal(groups.size, 10)
    assert.equal(groups.has('reserved') || groups.has('queued'), false)
    assert.match(layout, /data-edge="async-handoff"[\s\S]*证据异步交给计费/)
    assert.equal(groups.has('awaiting_evidence'), false)
    assert.equal(groups.has('awaiting_bill'), false)
    assert.match(groups.get('settling'), />结算中</)
    assert.match(groups.get('submitting'), /node-count[^>]*>1</)
    assert.match(groups.get('running'), /node-count[^>]*>0</)
    assert.match(groups.get('settling'), /node-count[^>]*>4</)
    for (const id of ['start', 'evidence', 'delivered', 'failed', 'settled']) assert.doesNotMatch(groups.get(id), /node-count/)
    assert.match(groups.get('submit_unknown'), /只查原单，不重复提交/)
    assert.match(groups.get('settled'), /不一定代表扣了费/)
    assert.doesNotMatch(layout, /node-count-rise|worker-settled|直接入账/)
    assert.doesNotMatch(layout, /data-edge="worker-settling"/)
    assert.match(layout, /data-edge="settling-settled"/)
  }
  const failureEdges = {
    'submit-failed': 'flow_failed_from_submitting',
    'run-failed': 'flow_failed_from_running',
    'review-failed': 'flow_failed_from_submit_unknown',
  }
  const branches = Object.keys(failureEdges)
  for (const { failed, lit } of [
    { failed: 0, lit: [] }, { failed: 3, lit: [] }, { failed: undefined, lit: [] },
    ...branches.map(edge => ({ failed: 1, lit: [edge] })),
    { failed: 2, lit: ['submit-failed', 'review-failed'] }, { failed: 3, lit: branches },
  ]) {
    const activeTasks = failed > 0 ? 0 : 2
    const queue = { flow_submitting: activeTasks, flow_running: activeTasks, flow_submit_unknown: activeTasks,
      ...(failed === undefined ? {} : { flow_failed: failed }),
      ...Object.fromEntries(lit.map(edge => [failureEdges[edge], 1])) }
    const html = await renderToString(h(component, { queue }))
    const failureNodes = [...html.matchAll(/<g data-node="failed"[^>]*>.*?<\/g>/gs)].map(([group]) => group)
    assert.equal(failureNodes.length, 2)
    for (const group of failureNodes) {
      if (failed > 0) {
        assert.match(group, new RegExp(`aria-label="失败：${failed}"`))
        assert.match(group, new RegExp(`class="node-count"[^>]*>${failed}<`))
      } else {
        assert.match(group, /aria-label="失败"/)
        assert.doesNotMatch(group, /node-count/)
      }
    }
    for (const edge of branches) {
      const paths = [...html.matchAll(new RegExp(`<g data-edge="${edge}"[^>]*>.*?</g>`, 'gs'))].map(([group]) => group)
      assert.equal(paths.length, 2)
      for (const path of paths) {
        assert.match(path, /class="branch-line"/)
        assert.equal(path.includes('class="branch-light"'), lit.includes(edge))
      }
    }
  }
  const litByStage = {
    flow_submitting: ['submit-direct'],
    flow_running: ['run-result'],
    flow_submit_unknown: ['review-result'],
    flow_settling: ['settling-settled'],
  }
  for (const [key, expected] of Object.entries(litByStage)) {
    const html = await renderToString(h(component, { queue: { [key]: 1 } }))
    const litEdges = [...html.matchAll(/<g data-edge="([^"]+)"[^>]*>(.*?)<\/g>/gs)]
      .filter(([, , group]) => group.includes('class="branch-light"')).map(([, edge]) => edge)
    assert.deepEqual(litEdges.sort(), [...expected, ...expected].sort())
  }
})

function createFlowRenderer() {
  return createRenderer({
    createElement: tag => ({ tag, children: [] }), createText: text => ({ text }), createComment: () => ({}),
    setText: (node, text) => { node.text = text }, setElementText: (node, text) => { node.text = text },
    patchProp: (node, key, _, value) => { node[key] = value },
    insert(node, parent, anchor) {
      node.parent = parent
      parent.children.splice(anchor ? parent.children.indexOf(anchor) : parent.children.length, 0, node)
    },
    remove(node) { node.parent.children.splice(node.parent.children.indexOf(node), 1) },
    parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1],
    querySelector: () => ({ children: [] }),
  })
}

test('only increases between valid snapshots highlight the new count in both layouts', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const component = await loadFlow()
  const renderer = createFlowRenderer()
  const root = { children: [] }
  const queue = shallowRef(null)
  const previousWindow = globalThis.window
  globalThis.window = { addEventListener() {}, removeEventListener() {} }
  const app = renderer.createApp({ render: () => h(component, { queue: queue.value }) })
  const byNode = (id, entry = root) => entry['data-node'] === id ? [entry] : (entry.children ?? []).flatMap(child => byNode(id, child))
  const counters = id => byNode(id).map(node => node.children.find(child => child.class?.includes('node-count')))
  async function update(value) { queue.value = value; await nextTick() }
  function check(id, number, rising = false) {
    assert.deepEqual(counters(id).map(node => [node?.text, node?.class.includes('node-count-rise')]), [[number, rising], [number, rising]])
  }
  try {
    app.mount(root)
    await update({ flow_running: 1, flow_settling: 0 })
    check('running', '1')
    await update({ flow_running: 2, flow_settling: 0 })
    check('running', '2', true)
    check('settling', '0')
    await update({ flow_running: 3, flow_settling: 0 })
    check('running', '3', true)
    t.mock.timers.tick(800)
    await nextTick()
    check('running', '3')
    await update({ flow_running: 3, flow_settling: 1 })
    check('running', '3')
    check('settling', '1', true)
    await update({ flow_running: 2, flow_settling: 0 })
    check('running', '2')
    check('settling', '0')
    await update(null)
    await update({ flow_running: 4 })
    check('running', '4')
  } finally {
    app.unmount()
    globalThis.window = previousWindow
  }
})

test('model failure drill-down transitions operator workspace with prefilled filters, keeps exact bounds and uses the scoped cursor', async () => {
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  const previousDocument = globalThis.document
  const previousWindow = globalThis.window
  globalThis.document = { addEventListener() {}, removeEventListener() {} }
  globalThis.window = { setInterval() {}, clearInterval() {} }
  const apps = []
  function mount(domain) {
    let state
    const app = renderer.createApp({ setup() { state = useWorkspace(domain); return () => null } })
    apps.push(app)
    app.mount({})
    return state
  }
  try {
    const operator = mount('admin')
    const creator = mount('user')
    await nextTick()
    const filters = { username: '', type: '', status: 'failed', model_id: '', offering_id: 'a0000000-0000-0000-0000-000000000001', from: '2026-12-15T10:10:01.123456+08:00', to: '2026-12-22T02:10:01.123456Z' }
    const calls = []
    operator.api.adminGenerations = async (request, cursor) => {
      calls.push([request, cursor])
      return { items: [{ id: `task-${calls.length}` }], status_counts: { failed: 4, succeeded: 2 }, next_cursor: cursor ? '' : 'next' }
    }
    creator.profile.value = { id: 'creator' }
    creator.api.adminGenerations = () => assert.fail('creator queried the operator list')

    const open = state => state.openModelFailureTasks(filters.offering_id, filters.from, filters.to)
    open(creator)
    open(operator)
    assert.equal(creator.currentTab.value, '概览')
    assert.equal(operator.currentTab.value, '概览', 'an unauthenticated operator cannot drill down')
    assert.deepEqual(calls, [])

    operator.profile.value = { id: 'operator' }
    operator.adminGenerationFilters.value.username = 'old_username'
    operator.adminGenerationFilters.value.type = 'video'
    open(operator)
    assert.equal(operator.currentTab.value, '生成任务')
    assert.equal(operator.adminGenerationStatus.value, 'failed')
    assert.equal(operator.adminGenerationFilters.value.offering_id, filters.offering_id)
    for (const bound of ['from', 'to']) {
      const local = operator.adminGenerationFilters.value[bound]
      assert.match(local, /^2026-12-\d\dT\d\d:\d\d:\d\d$/)
      assert.equal(Date.parse(`${local}+08:00`), Math.floor(Date.parse(filters[bound]) / 1000) * 1000)
    }
    await new Promise(resolve => setImmediate(resolve))
    assert.deepEqual(calls, [[filters, '']])
    assert.deepEqual(operator.adminGenerationCounts.value, { failed: 4, succeeded: 2 })
    await operator.nextAdminGenerations()
    assert.deepEqual(calls.at(-1), [filters, 'next'])
    assert.deepEqual(operator.adminGenerations.value.map(task => task.id), ['task-1', 'task-2'])
    operator.adminGenerationFilters.value.username = 'unsubmitted_draft'
    await operator.selectAdminGenerationStatus('succeeded')
    assert.deepEqual(calls.at(-1), [{ ...filters, status: 'succeeded' }, ''])
    assert.deepEqual(operator.adminGenerations.value.map(task => task.id), ['task-3'])
    await operator.selectAdminGenerationStatus('')
    assert.deepEqual(calls.at(-1), [{ ...filters, status: '' }, ''])
    assert.equal(operator.adminGenerationStatus.value, '')
    await operator.selectAdminGenerationStatus('succeeded')
    operator.adminGenerationFilters.value.username = ''
    operator.adminGenerationFilters.value.offering_id = ''
    filters.offering_id = ''
    await operator.applyAdminGenerationFilters()
    assert.deepEqual(calls.at(-1), [{ ...filters, status: 'succeeded', model_id: '' }, ''])
    operator.adminGenerationFilters.value.username = 'creator'
    await operator.applyAdminGenerationFilters('running')
    assert.deepEqual(calls.at(-1), [{ ...filters, status: 'running', username: 'creator', model_id: '' }, ''])
    await operator.nextAdminGenerations()
    assert.deepEqual(calls.at(-1), [{ ...filters, status: 'running', username: 'creator', model_id: '' }, 'next'])
    for (const status of ['submit_unknown', 'expired', 'failed']) {
      await operator.selectAdminGenerationStatus(status)
      assert.deepEqual(calls.at(-1), [{ ...filters, status, username: 'creator', model_id: '' }, ''])
      assert.equal(operator.adminGenerationStatus.value, status)
    }
    await operator.nextAdminGenerations()
    operator.adminGenerationFilters.value.username = 'still_a_draft'
    operator.api.adminGenerations = async (request, cursor) => {
      calls.push([request, cursor])
      return { items: [{ id: 'fresh-task' }], status_counts: { failed: 5, succeeded: 3 } }
    }
    await operator.refreshAdminGenerations()
    assert.deepEqual(calls.at(-1), [{ ...filters, username: 'creator', model_id: '' }, ''])
    assert.equal(operator.adminGenerationStatus.value, 'failed')
    assert.deepEqual(operator.adminGenerations.value.map(task => task.id), ['fresh-task'])
    assert.deepEqual(operator.adminGenerationCounts.value, { failed: 5, succeeded: 3 })
    assert.equal(operator.adminGenerationFilters.value.username, 'still_a_draft')
    operator.adminGenerationFilters.value.username = 'creator'
    operator.adminGenerationFilters.value.from = ''
    await operator.applyAdminGenerationFilters('failed')
    assert.deepEqual(calls.at(-1), [{ ...filters, username: 'creator', from: '' }, ''])
    operator.adminGenerationFilters.value.to = ''
    await operator.applyAdminGenerationFilters('failed')
    assert.deepEqual(calls.at(-1), [{ ...filters, username: 'creator', from: '', to: '' }, ''])
    await operator.refreshAdminGenerations()
    assert.deepEqual(calls.at(-1), [{ ...filters, username: 'creator', from: '', to: '' }, ''])
  } finally {
    for (const app of apps) app.unmount()
    globalThis.document = previousDocument
    globalThis.window = previousWindow
  }
})

test('closing an operator task refreshes the first page using the submitted filters', async () => {
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  const previousDocument = globalThis.document
  const previousWindow = globalThis.window
  globalThis.document = { addEventListener() {}, removeEventListener() {} }
  globalThis.window = { setInterval() {}, clearInterval() {} }
  let state
  const app = renderer.createApp({ setup() { state = useWorkspace('admin'); return () => null } })
  app.mount({})
  try {
    await nextTick()
    const calls = []
    const filters = { username: 'alice', type: '', model_id: '', status: 'submit_unknown', from: '', to: '' }
    const task = { id: 'task-1', status: 'submit_unknown' }
    let closed = false
    state.api.adminGenerations = async (request, cursor) => {
      calls.push(['list', request, cursor])
      return closed ? { items: [], status_counts: { expired: 1 } } : { items: [task], status_counts: { submit_unknown: 1 }, next_cursor: 'next' }
    }
    state.api.closeGeneration = async (id, reason) => {
      calls.push(['close', id, reason])
      if (reason === 'fail') throw new Error('该任务当前不能结束')
      closed = true
      return { id, status: 'expired', status_reason: 'operator_closed', replayed: false }
    }

    assert.equal(await state.closeAdminGeneration(task.id, '验收'), false)
    assert.deepEqual(calls, [])
    state.profile.value = { id: 'operator' }
    state.currentTab.value = '生成任务'
    state.adminGenerationFilters.value.username = 'alice'
    await state.applyAdminGenerationFilters('submit_unknown')
    assert.deepEqual(state.adminGenerations.value, [task])
    assert.equal(state.adminGenerationCursor.value, 'next')

    assert.equal(await state.closeAdminGeneration(task.id, 'fail'), false)
    assert.equal(state.alert.value, '该任务当前不能结束')
    assert.deepEqual(state.adminGenerations.value, [task])
    state.adminGenerationFilters.value.username = 'unsubmitted draft'
    assert.equal(await state.closeAdminGeneration(task.id, '验收'), true)
    assert.deepEqual(calls, [['list', filters, ''], ['close', task.id, 'fail'], ['close', task.id, '验收'], ['list', filters, '']])
    assert.deepEqual(state.adminGenerations.value, [])
    assert.equal(state.adminGenerationCursor.value, '')
    assert.deepEqual(state.adminGenerationCounts.value, { expired: 1 })
    assert.equal(state.alert.value, '')
    assert.equal(state.success.value, '任务已结束')
  } finally {
    app.unmount()
    globalThis.document = previousDocument
    globalThis.window = previousWindow
  }
})

test('overview work queues reset unrelated drafts and reload with the applied billing or review scope', async () => {
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  const previousDocument = globalThis.document, previousWindow = globalThis.window
  globalThis.document = { addEventListener() {}, removeEventListener() {} }
  globalThis.window = { setInterval() {}, clearInterval() {} }
  let state
  const app = renderer.createApp({ setup() { state = useWorkspace('admin'); return () => null } })
  app.mount({})
  try {
    await nextTick()
    const calls = []
    state.api.adminGenerations = async (filters, cursor) => {
      calls.push([filters, cursor])
      return { items: [], next_cursor: cursor ? '' : 'next' }
    }
    state.openQueueTasks({ settlement_status: 'awaiting_bill' })
    assert.deepEqual(calls, [], 'requires an authenticated operator')
    state.profile.value = { id: 'operator' }
    state.adminGenerationFilters.value.username = 'old_draft'
    state.openQueueTasks({ settlement_status: 'awaiting_bill' })
    await new Promise(setImmediate)
    assert.equal(state.currentTab.value, '生成任务')
    assert.equal(state.adminGenerationFilters.value.settlement_status, 'awaiting_bill')
    assert.equal(state.adminGenerationFilters.value.username, '')
    state.adminGenerationFilters.value.needs_review = true
    await state.nextAdminGenerations()
    assert.equal(calls.at(-1)[0].needs_review, undefined)
    assert.equal(calls.at(-1)[0].settlement_status, 'awaiting_bill')
    assert.equal(calls.at(-1)[1], 'next')
    state.openQueueTasks({ needs_review: true })
    await new Promise(setImmediate)
    assert.equal(state.adminGenerationFilters.value.settlement_status, undefined)
    assert.equal(state.adminGenerationFilters.value.needs_review, true)
    assert.equal(calls.at(-1)[0].needs_review, true)
    assert.equal(calls.at(-1)[1], '')
  } finally {
    app.unmount()
    globalThis.document = previousDocument
    globalThis.window = previousWindow
  }
})
