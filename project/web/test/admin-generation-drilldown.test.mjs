import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer } from 'vue'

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
  '../shared/points.ts': sourceURL('shared/points').href,
  '../utils/referral-groups': sourceURL('utils/referral-groups').href,
}
const workspaceSource = transpile('workspace/use-workspace')
  .replaceAll('import.meta.env.', 'env.')
  .replace(/from ['"]([^'"]+)['"]/g, (_, name) => `from ${JSON.stringify(workspaceImports[name])}`)
const { useWorkspace } = await import(toModule(`const env = { VITE_API_MODE: 'mock' }; ${workspaceSource}`))

test('task flow groups historically expired jobs under failure', () => {
  const flow = readFileSync(new URL('../src/modules/admin-generations/GenerationFlow.vue', import.meta.url), 'utf8')
  assert.doesNotMatch(flow, /id: 'expired'/)
  assert.match(flow, /id: 'resume-to-result', from: 'resume', to: 'result'/)
  assert.match(flow, /props\.counts\.expired/)
  assert.match(flow, /id: 'succeeded', column: 7, row: 1/)
  assert.match(flow, /id: 'failed', column: 4, row: 2/)
  assert.match(flow, /id: 'resume', column: 5, row: 2/)
  assert.doesNotMatch(flow, /resume-outcomes|recovery-label/)
  assert.match(flow, /上游明确失败/)
  assert.match(flow, /id: 'submitting-timeout-to-failed', from: 'submitting', to: 'failed'/)
  assert.match(flow, /id: 'resume-to-failed', from: 'resume', to: 'failed'/)
  assert.doesNotMatch(flow, /emit\('select'/)
  const list = readFileSync(new URL('../src/modules/admin-generations/index.vue', import.meta.url), 'utf8')
  assert.match(list, /v-model:value="state\.adminGenerationFilters\.status"/)
  assert.doesNotMatch(list, /@select="state\.selectAdminGenerationStatus"/)
})

test('task flow animates from a positive source count, never from the destination count alone', () => {
  const flow = readFileSync(new URL('../src/modules/admin-generations/GenerationFlow.vue', import.meta.url), 'utf8')
  assert.match(flow, /const hasFlow = \(edge: FlowEdge\) => \(count\(edge\.from\) \?\? 0\) > 0\n/)
  assert.match(flow, /\{\{ formatBusinessNumber\(count\(node\.id\)\) \}\}/)
  assert.match(flow, /<path v-if="hasFlow\(edge\)"[^>]*class="branch-light"/)
  assert.doesNotMatch(flow, /\bambient\b/)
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
    operator.adminGenerationFilters.value.username = 'unsubmitted_draft'
    operator.adminGenerationFilters.value.status = 'reserved'
    await operator.applyAdminGenerationQuickFilter({ type: 'image' })
    assert.deepEqual(calls.at(-1), [{ ...filters, status: 'running', username: 'creator', model_id: '', type: 'image' }, ''])
    assert.equal(operator.adminGenerationAppliedType.value, 'image')
    assert.equal(operator.adminGenerationFilters.value.username, 'unsubmitted_draft')
    assert.equal(operator.adminGenerationFilters.value.status, 'reserved')
    await operator.applyAdminGenerationQuickFilter({ status: 'failed' })
    assert.deepEqual(calls.at(-1), [{ ...filters, status: 'failed', username: 'creator', model_id: '', type: 'image' }, ''])
    await operator.applyAdminGenerationQuickFilter({ type: '' })
    assert.equal(operator.adminGenerationAppliedType.value, '')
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
  } finally {
    for (const app of apps) app.unmount()
    globalThis.document = previousDocument
    globalThis.window = previousWindow
  }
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
