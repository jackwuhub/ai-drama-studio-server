import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer } from 'vue'

const toModule = source => `data:text/javascript,${encodeURIComponent(source)}`
const src = path => new URL(`../src/${path}.ts`, import.meta.url).href
const imports = {
  vue: import.meta.resolve('vue'),
  '../api': toModule(`export * from '${src('api/types')}'; export * from '${src('api/client')}'`),
  '../api/mock': toModule(`import { ApiClient } from '${src('api/client')}'
    export function createMockApi(domain) { return new ApiClient(domain, fetch) }`),
  '../api/types': src('api/types'),
  '../shared/sensitive-attempt': src('shared/sensitive-attempt'),
  '../shared/business-time.ts': src('shared/business-time'),
  '../shared/points.ts': src('shared/points'),
  '../utils/referral-groups': src('utils/referral-groups'),
}
const js = ts.transpileModule(readFileSync(new URL(src('workspace/use-workspace')), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText
const { useWorkspace } = await import(toModule(`const env = { VITE_API_MODE: 'mock' };
${js.replaceAll('import.meta.env.', 'env.').replace(/from ['"]([^'"]+)['"]/g, (_, name) => `from ${JSON.stringify(imports[name])}`)}`))

test('task navigation, pagination, filters and polling all request scoped summary counts', async t => {
  let tick
  let visibilityChanged
  const requests = []
  const originalWindow = globalThis.window, originalDocument = globalThis.document
  globalThis.document = { visibilityState: 'visible', addEventListener(name, callback) { if (name === 'visibilitychange') visibilityChanged = callback }, removeEventListener() {} }
  globalThis.window = { setInterval(callback, delay) { tick = callback; assert.equal(delay, 5000); return 1 }, clearInterval() {}, setTimeout, clearTimeout }
  const media = { all: 42, in_progress: 0, download_available: 10, unfinished: 3 }
  const video = { all: 17, in_progress: 0, download_available: 2, unfinished: 1 }
  const zero = { all: 0, in_progress: 0, download_available: 0, unfinished: 0 }
  let videoSummary = video
  t.mock.method(globalThis, 'fetch', async (path, request) => {
    const url = new URL(path, 'https://example.invalid')
    requests.push({ url, request })
    const query = url.searchParams
    const type = query.get('type'), cursor = query.get('cursor'), status = query.get('status')
    const summary = type === 'media' ? media : type === 'video' ? videoSummary : zero
    const items = status ? [] : [{ id: cursor ? 'second' : 'first' }]
    return Response.json({ items, next_cursor: cursor || status ? '' : 'next', status_counts: {},
      ...(query.get('include_summary') === 'true' && { summary }) })
  })
  let state
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  const app = renderer.createApp({ setup() { state = useWorkspace('user'); return () => null } })
  app.mount({})
  try {
    state.api.setToken('owner-session')
    state.profile.value = { id: 'owner' }
    await state.chooseTab('生成任务')
    assert.deepEqual(state.generationSummary.value, media)
    await state.nextGenerations()
    assert.deepEqual(state.generations.value.map(task => task.id), ['first', 'second'])
    assert.deepEqual(state.generationSummary.value, media)
    await state.selectGenerationStatus('in_progress')
    assert.deepEqual(state.generations.value, [])
    assert.deepEqual(state.generationSummary.value, media)
    await state.selectGenerationType('video')
    assert.deepEqual(state.generationSummary.value, video)
    await state.selectGenerationDownloadable(true)
    assert.deepEqual(state.generationSummary.value, video)
    videoSummary = { ...video, download_available: 1 }
    await tick()
    assert.deepEqual(state.generationSummary.value, videoSummary)
    await state.selectGenerationType('image')
    assert.deepEqual(state.generationSummary.value, zero)
    assert.equal(requests.length, 7)
    for (const { url, request } of requests) {
      assert.equal(url.pathname, '/api/v1/generations')
      assert.equal(url.searchParams.get('include_summary'), 'true')
      assert.equal(url.searchParams.has('api_key_id'), false)
      assert.equal(request.method, 'GET')
      assert.equal(request.headers.Authorization, 'Bearer owner-session')
    }
    assert.equal(requests[1].url.searchParams.get('cursor'), 'next')
    assert.equal(requests[2].url.searchParams.get('status'), 'in_progress')
    assert.equal(requests[5].url.searchParams.get('download_available'), 'true')
    assert.ok(requests[5].request.signal instanceof AbortSignal)

    // Overview's list-only call must not pay for the extra count query.
    await state.api.generations('media', '', '', false, 5)
    assert.equal(requests.at(-1).url.searchParams.has('include_summary'), false)

    // Faster polling still has one in-flight read, never submits or refreshes
    // upstream work, and discards responses after the page becomes hidden.
    let pending, pendingSignal, readCount = 0
    const before = state.generations.value
    t.mock.method(state.api, 'generations', (_type, _cursor, _status, _available, _limit, signal) => {
      readCount++
      pendingSignal = signal
      return new Promise(resolve => { pending = resolve })
    })
    const polling = tick()
    await new Promise(setImmediate)
    await tick()
    assert.equal(readCount, 1)
    document.visibilityState = 'hidden'
    visibilityChanged()
    assert.equal(pendingSignal.aborted, true)
    pending({ items: [{ id: 'late-task' }], summary: media, status_counts: {} })
    await polling
    assert.equal(state.generations.value, before)
    await tick()
    assert.equal(readCount, 1)
  } finally {
    app.unmount()
    globalThis.window = originalWindow
    globalThis.document = originalDocument
  }
})
