import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer, reactive } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { ApiError } from '../src/api/client.ts'
import { asyncSubmissionTimeoutNote, generationStatusLabel, queueFailureReason, taskSettlementLabel } from '../src/modules/generations/status.ts'

const url = new URL('../src/modules/user-generations/index.vue', import.meta.url)
const source = readFileSync(url, 'utf8')
const { descriptor } = parse(source)
const script = compileScript(descriptor, { id: 'user-generation-task-test' }).content
const js = ts.transpileModule(script, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
const linked = js.replace(/from ['"](vue|@ant-design\/icons-vue|\.\.?\/[^'"]+)['"]/g, (_, name) => {
  const path = name === 'vue' ? import.meta.resolve(name)
    : name === '@ant-design/icons-vue' ? 'data:text/javascript,export const DownloadOutlined = {}, EyeOutlined = {}, ReloadOutlined = {}'
    : name.endsWith('.vue') ? 'data:text/javascript,export default {}' : new URL(name.endsWith('.ts') ? name : `${name}.ts`, url).href
  return `from ${JSON.stringify(path)}`
})
const { default: component } = await import(`data:text/javascript,${encodeURIComponent(linked)}`)
const renderer = createRenderer({ createComment: () => ({}), insert: () => {}, remove: () => {} })

test('an expired unconfirmed submission never claims the provider was not called', () => {
  const task = { async_text: true, status: 'expired', status_reason: 'SUBMIT_TIMEOUT_UNCONFIRMED' }
  assert.match(asyncSubmissionTimeoutNote(task), /无法确认上游是否受理.*不会自动重发/)
  assert.equal(queueFailureReason(task), '')
  assert.equal(asyncSubmissionTimeoutNote({ ...task, async_text: false }), '')
  assert.equal(asyncSubmissionTimeoutNote({ ...task, status: 'submit_unknown' }), '')
})

test('customer confirmation copy only occurs in task detail and depends on a strict verified marker', () => {
  const template = descriptor.template.content
  const [list, detail] = template.split('<a-modal :open="!!state.selectedGeneration"')
  assert.ok(detail)
  assert.doesNotMatch(list, /upstream_bill_verified|账单已复核/)
  assert.match(detail, /v-if="state\.selectedGeneration\.upstream_bill_verified === true" class="muted">账单已复核。/)
  assert.doesNotMatch(detail, /上游账单已复核/)
})
function mount(options) {
  const state = reactive({ generationStatus: '', generationDownloadable: false, generationUnfinished: false,
    generationSummary: null, ...options })
  const app = renderer.createApp({ ...component, render: () => null }, { state })
  return { app, state, view: app.mount({}).$.setupState }
}

const image = { id: 'image-1', type: 'image', status: 'succeeded', download_available: true, result_state: 'available' }
const video = { ...image, id: 'video-1', type: 'video' }
const blob = new Blob(['preview'], { type: 'image/png' })
const turn = () => new Promise(setImmediate)

test('top filters use mutually exclusive workspace selections', () => {
  const calls = []
  const { app, state, view } = mount({
    selectGenerationStatus: value => calls.push(['status', value]),
    selectGenerationDownloadable: value => calls.push(['downloadable', value]),
    selectGenerationUnfinished: value => calls.push(['unfinished', value]),
  })
  try {
    assert.deepEqual(view.filters.map(filter => filter.label), ['全部', '生成中', '可下载', '未完成'])
    view.selectFilter('all')
    view.selectFilter('running')
    view.selectFilter('downloadable')
    state.generationDownloadable = true
    assert.equal(view.activeFilter, 'downloadable')
    view.selectFilter('unfinished')
    state.generationDownloadable = false
    state.generationUnfinished = true
    assert.equal(view.activeFilter, 'unfinished')
    view.selectFilter('all')
    assert.deepEqual(calls, [['status', 'in_progress'], ['downloadable', true], ['unfinished', true], ['status', '']])
    assert.match(source, /:aria-pressed="activeFilter === filter\.key"/)
  } finally {
    app.unmount()
  }
})

test('four cards show server totals, not the current list page or active status', () => {
  const { app, state, view } = mount({ generations: [image] })
  const cardCounts = () => view.filters.map(filter => view.filterCount(filter.countKey))
  try {
    assert.deepEqual(cardCounts(), ['—', '—', '—', '—'])
    state.generationSummary = { all: 15234, in_progress: 0, download_available: 1537, unfinished: 16 }
    assert.deepEqual(cardCounts(), ['1.52万', '0', '1537', '16'])
    state.generationStatus = 'in_progress'
    state.generations = []
    assert.equal(view.activeFilter, 'running')
    assert.deepEqual(cardCounts(), ['1.52万', '0', '1537', '16'])
    state.generationType = 'image'
    state.generationSummary = { all: 12, in_progress: 0, download_available: 1, unfinished: 8 }
    assert.deepEqual(cardCounts(), ['12', '0', '1', '8'])
    assert.match(descriptor.template.content, /<strong class="filter-count">\{\{ filterCount\(filter\.countKey\) \}\}<\/strong>/)
  } finally {
    app.unmount()
  }
})

test('task page filters by media type and result without fetching or selecting API Keys', () => {
  const workspace = readFileSync(new URL('../src/workspace/use-workspace.ts', import.meta.url), 'utf8')
  assert.doesNotMatch(source, /generation-key-filter|selectGenerationKey|generationKeys/)
  assert.doesNotMatch(workspace, /generationKey(?:s)?\.value|selectGenerationKey/)
  assert.match(descriptor.template.content, /:value="state\.generationType"[^>]*@change="state\.selectGenerationType"/)
})

test('async queue is probed, filters by its own status and refreshes only platform reads', () => {
  const workspace = readFileSync(new URL('../src/workspace/use-workspace.ts', import.meta.url), 'utf8')
  const calls = []
  const { app, state, view } = mount({ selectGenerationStatus: value => calls.push(value) })
  try {
    assert.equal(view.filters.some(filter => filter.key === 'queued'), false)
    state.generationSummary = { all: 11, platform_queued: 0 }
    assert.equal(view.filters.some(filter => filter.key === 'queued'), true)
    assert.equal(view.filterCount('platform_queued'), '0')
    view.selectFilter('queued')
    assert.deepEqual(calls, ['platform_queued'])
    assert.equal(taskSettlementLabel({ status: 'platform_queued', settlement_status: 'not_applicable' }), '未计费')
    assert.equal(taskSettlementLabel({ status: 'failed', status_reason: 'ASYNC_QUEUE_TIMEOUT' }), '未计费')
    assert.equal(taskSettlementLabel({ status: 'failed', status_reason: 'QUEUE_INSUFFICIENT_QUOTA' }), '未计费')
    assert.match(workspace, /'media_or_async_text'/)
    assert.match(workspace, /if \(task\.status !== 'platform_queued' && !task\.async_text\)\s*{\s*try { await api\.refreshGeneration/)
  } finally { app.unmount() }
})

test('explicit async text result is fetched on request and forgotten when switching tasks', async () => {
  const calls = []
  const task = { id: 'text-1', type: 'text', async_text: true, status: 'settlement_pending', delivery_status: 'delivered', result_state: 'available' }
  const { app, state, view } = mount({ selectedGeneration: task, api: {
    async asyncGenerationText(id, signal) {
      calls.push({ id, signal })
      return { task_id: id, text: '<strong>literal text</strong>\nfull response', expires_at: new Date(Date.now() + 60_000).toISOString() }
    },
  } })
  try {
    assert.equal(calls.length, 0)
    assert.equal(view.canReadText({ ...task, delivery_status: 'pending' }), false)
    assert.equal(view.resultLabel(task), '可查看正文')
    await view.loadTextResult()
    assert.equal(calls.length, 1)
    assert.equal(view.textResult.text, '<strong>literal text</strong>\nfull response')
    assert.doesNotMatch(source, /v-html/)
    state.selectedGeneration = { ...task, status: 'succeeded' }
    assert.ok(view.textResult)
    state.selectedGeneration = { ...task, id: 'text-2' }
    assert.equal(view.textResult, null)
    assert.equal(calls.length, 1)
  } finally { app.unmount() }
})

test('async result expiry is shown without retrying generation and a late response cannot leak into another task', async () => {
  const task = { id: 'text-1', type: 'text', async_text: true, status: 'succeeded', delivery_status: 'delivered', result_state: 'available' }
  let resolveResult, requestSignal, requests = 0
  const { app, state, view } = mount({ selectedGeneration: task, api: {
    asyncGenerationText(_id, signal) {
      requestSignal = signal
      if (++requests === 2) return Promise.reject(new ApiError('expired', 410))
      return new Promise(resolve => { resolveResult = resolve })
    },
  } })
  try {
    const loading = view.loadTextResult()
    state.selectedGeneration = { ...task, id: 'text-2' }
    assert.equal(requestSignal.aborted, true)
    resolveResult({ task_id: task.id, text: 'old result', expires_at: new Date(Date.now() + 60_000).toISOString() })
    await loading
    assert.equal(view.textResult, null)
    await view.loadTextResult()
    assert.equal(view.textState, 'expired')
    await view.loadTextResult()
    assert.equal(requests, 2)
  } finally { app.unmount() }
})

test('task stage and result availability are independent; exact billing amounts stay in detail', () => {
  const { app, view } = mount({})
  try {
    assert.equal(generationStatusLabel('queued'), '排队中')
    assert.equal(generationStatusLabel('settlement_pending'), '待结算')
    assert.equal(generationStatusLabel('submit_unknown'), '提交待确认')
    assert.equal(generationStatusLabel('internal-diagnostic'), '状态暂不可用')
    assert.equal(view.resultLabel({ ...video, status: 'settlement_pending' }), '可下载')
    const awaitingBill = { ...video, status: 'settlement_pending', settlement_status: 'awaiting_bill', delivery_status: 'delivered', actual_charged_points: null }
    assert.equal(view.resultLabel(awaitingBill), '可下载')
    assert.equal(taskSettlementLabel(awaitingBill), '结算中')
    assert.equal(taskSettlementLabel({ ...awaitingBill, settlement_status: 'awaiting_evidence' }), '结算中')
    const undelivered = { ...image, settlement_status: 'settled', actual_charged_points: '1.000000', delivery_status: 'unconfirmed', download_available: false, result_state: 'unavailable' }
    assert.equal(view.resultLabel(undelivered), '交付待确认')
    assert.equal(view.chargedWithoutDelivery(undelivered), true)
    assert.equal(view.chargedWithoutDelivery({ ...undelivered, delivery_status: 'pending' }), true)
    assert.equal(view.chargedWithoutDelivery({ ...undelivered, result_state: 'expired' }), false)
    assert.equal(view.chargedWithoutDelivery({ ...undelivered, actual_charged_points: '0.000000' }), false)
    assert.equal(view.chargedWithoutDelivery({ ...undelivered, actual_charged_points: null }), false)
    assert.equal(view.chargedWithoutDelivery(awaitingBill), false)
    assert.equal(view.resultLabel({ ...image, result_state: 'expired' }), '结果已过期')
    assert.equal(view.canSave({ ...image, result_state: 'expired' }), false)
    assert.equal(view.resultLabel({ ...image, download_available: false, result_state: 'unavailable' }), '暂无可下载结果')
    assert.equal(view.resultLabel({ ...image, download_available: false, result_state: 'pending' }), '等待结果')
    assert.equal(view.resultLabel({ ...image, status: 'submit_unknown', download_available: false, result_state: 'pending' }), '结果待确认')
    assert.equal(view.resultLabel({ ...image, status: 'expired', download_available: false, result_state: 'pending' }), '暂无可下载结果')
    const table = descriptor.template.content.match(/<a-table [\s\S]*?<\/a-table>/)?.[0]
    assert.ok(table)
    assert.match(table, /record\.updated_at/)
    assert.doesNotMatch(table, /积分|_points|<progress/)
    assert.match(source, /<details[^>]+>\s*<summary>积分明细<\/summary>/)
    assert.match(source, /state\.refreshGenerationProgress\(state\.selectedGeneration\)/)
  } finally {
    app.unmount()
  }
})

test('preview starts images, defers video, retries errors, and revokes local URLs', async () => {
  const calls = []
  const videoBlob = new Blob(['video'], { type: 'video/mp4' })
  const { app, state, view } = mount({
    selectedGeneration: image,
    api: {
      async generationImage(id, signal) { calls.push({ id, signal }); return blob },
      async generationVideo(id, signal) {
        calls.push({ id, signal })
        if (calls.length === 2) throw new Error('service unavailable')
        return videoBlob
      },
    },
  })
  try {
    await turn()
    assert.equal(view.previewState, 'ready')
    assert.equal(view.preview.blob, blob)
    const imageUrl = view.preview.url
    assert.equal((await fetch(imageUrl)).ok, true)
    state.selectedGeneration = { ...image, updated_at: '2026-12-18T00:00:00Z' }
    assert.equal(view.preview.url, imageUrl)
    state.selectedGeneration = video
    assert.equal(view.previewState, 'idle')
    assert.equal(calls.length, 1)
    await assert.rejects(fetch(imageUrl), TypeError)
    await view.loadPreview()
    assert.equal(view.previewState, 'error')
    await view.loadPreview()
    assert.equal(view.previewState, 'ready')
    assert.equal(view.preview.blob, videoBlob)
    assert.equal(calls.length, 3)
    assert.ok(calls.every(({ signal }) => signal instanceof AbortSignal))
    const videoUrl = view.preview.url
    view.previewFailed({ currentTarget: { getAttribute: () => videoUrl } })
    assert.equal(view.previewState, 'error')
    await assert.rejects(fetch(videoUrl), TypeError)
    await view.loadPreview()
    const activeUrl = view.preview.url
    state.selectedGeneration = { ...video, result_state: 'expired', download_available: false }
    assert.equal(view.preview, null)
    await assert.rejects(fetch(activeUrl), TypeError)
    state.selectedGeneration = image
    await turn()
    const shownUrl = view.preview.url
    state.selectedGeneration = null
    await assert.rejects(fetch(shownUrl), TypeError)
    assert.match(source, /<video [^>]+controls[^>]+playsinline/)
    assert.match(source, /state\.downloadGeneration\(state\.selectedGeneration, preview\?\.blob\)/)
  } finally {
    app.unmount()
  }
})

test('replacing or disposing detail aborts pending authenticated media and ignores late resolution', async () => {
  const requests = []
  const { app, state, view } = mount({
    selectedGeneration: image,
    api: { generationImage: (id, signal) => new Promise(resolve => requests.push({ id, signal, resolve })) },
  })
  try {
    assert.equal(view.previewState, 'loading')
    state.selectedGeneration = { ...image, id: 'image-2' }
    assert.equal(requests[0].signal.aborted, true)
    requests[0].resolve(blob)
    await turn()
    assert.equal(view.preview, null)
    assert.equal(view.previewState, 'loading')
    requests[1].resolve(blob)
    await turn()
    assert.equal(view.previewState, 'ready')
    const url = view.preview.url
    state.selectedGeneration = { ...image, id: 'image-3' }
    await assert.rejects(fetch(url), TypeError)
    assert.equal(requests[2].signal.aborted, false)
  } finally {
    app.unmount()
  }
  assert.equal(requests[2].signal.aborted, true)
  requests[2].resolve(blob)
  await turn()
  assert.equal(view.preview, null)
})
