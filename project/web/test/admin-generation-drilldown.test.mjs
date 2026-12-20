import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer } from 'vue'
import { generationStatusTrend } from '../src/modules/admin-overview/charts.ts'

const toModule = source => `data:text/javascript,${encodeURIComponent(source)}`
const sourceURL = path => new URL(`../src/${path}.ts`, import.meta.url)
const transpile = path => ts.transpileModule(readFileSync(sourceURL(path), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText
const apiSource = `export * from '${sourceURL('api/types')}'; export * from '${sourceURL('api/client')}'`
const workspaceImports = {
  vue: import.meta.resolve('vue'),
  '../api': toModule(apiSource),
  '../api/mock': toModule(`export function createMockApi() { return { hasSession: () => false } }`),
  '../api/types': sourceURL('api/types').href,
  '../shared/sensitive-attempt': sourceURL('shared/sensitive-attempt').href,
  '../shared/business-time.ts': sourceURL('shared/business-time').href,
  '../utils/referral-groups': sourceURL('utils/referral-groups').href,
}
const workspaceSource = transpile('workspace/use-workspace')
  .replaceAll('import.meta.env.', 'env.')
  .replace(/from ['"]([^'"]+)['"]/g, (_, name) => `from ${JSON.stringify(workspaceImports[name])}`)
const { useWorkspace } = await import(toModule(`const env = { VITE_API_MODE: 'mock' }; ${workspaceSource}`))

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
    const filters = { username: '', type: '', status: 'failed', model_id: 'Vendor/Model+1', from: '2026-12-15T10:10:01.123456+08:00', to: '2026-12-22T02:10:01.123456Z' }
    const calls = []
    operator.api.adminGenerations = async (request, cursor) => {
      calls.push([request, cursor])
      return { items: [{ id: `task-${calls.length}` }], status_counts: { failed: 4, succeeded: 2 }, next_cursor: cursor ? '' : 'next' }
    }
    creator.profile.value = { id: 'creator' }
    creator.api.adminGenerations = () => assert.fail('creator queried the operator list')

    const open = state => state.openModelFailureTasks(filters.model_id, filters.from, filters.to)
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
    assert.equal(operator.adminGenerationFilters.value.model_id, filters.model_id)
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
    await operator.selectAdminGenerationStatus('succeeded')
    assert.deepEqual(calls.at(-1), [{ ...filters, status: 'succeeded' }, ''])
    operator.adminGenerationFilters.value.model_id = ''
    await operator.applyAdminGenerationFilters()
    assert.deepEqual(calls.at(-1), [{ ...filters, status: 'succeeded', model_id: '' }, ''])
    operator.adminGenerationFilters.value.username = 'creator'
    await operator.applyAdminGenerationFilters('running')
    assert.deepEqual(calls.at(-1), [{ ...filters, status: 'running', username: 'creator', model_id: '' }, ''])
    await operator.nextAdminGenerations()
    assert.deepEqual(calls.at(-1), [{ ...filters, status: 'running', username: 'creator', model_id: '' }, 'next'])
  } finally {
    for (const app of apps) app.unmount()
    globalThis.document = previousDocument
    globalThis.window = previousWindow
  }
})

test('task trend displays seven days of status lines without an all-task series', () => {
  const days = Array.from({ length: 8 }, (_, i) => ({
    date: `2026-12-${14 + i}`, jobs: 42, succeeded: i, failed: 0, submit_unknown: 1, settlement_pending: 2,
  }))
  assert.equal(generationStatusTrend(days, null), null)
  const chart = generationStatusTrend(days, '2026-12-20T16:00:00Z')
  assert.deepEqual(chart.xAxis.data, days.slice(1).map(day => day.date))
  assert.deepEqual(chart.series.map(series => series.name), ['已完成', '失败', '提交待确认', '待结算'])
  assert.ok(chart.series.every(series => series.type === 'line'))
  assert.deepEqual(chart.series[0].data, [1, 2, 3, 4, 5, 6, null])
  assert.deepEqual(chart.series[1].data, [0, 0, 0, 0, 0, 0, null])
})

test('closing an operator task refreshes the first page using the submitted filters', async () => {
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  const previousDocument = globalThis.document
  globalThis.document = { addEventListener() {}, removeEventListener() {} }
  let state
  const app = renderer.createApp({ setup() { state = useWorkspace('admin'); return () => null } })
  app.mount({})
  try {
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
  }
})
