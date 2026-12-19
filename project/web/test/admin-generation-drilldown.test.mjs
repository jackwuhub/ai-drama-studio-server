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
      assert.equal(new Date(local).getTime(), Math.floor(Date.parse(filters[bound]) / 1000) * 1000)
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
  } finally {
    for (const app of apps) app.unmount()
    globalThis.document = previousDocument
    globalThis.window = previousWindow
  }
})
