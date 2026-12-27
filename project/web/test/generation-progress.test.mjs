import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer, reactive } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'

const source = readFileSync(new URL('../src/modules/generations/GenerationProgress.vue', import.meta.url), 'utf8')
const { descriptor } = parse(source)
const script = compileScript(descriptor, { id: 'generation-progress-test' }).content
const js = ts.transpileModule(script, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
const linked = js.replaceAll('from \'vue\'', `from '${import.meta.resolve('vue')}'`)
  .replace('from \'../../shared/business-number.ts\'', `from '${new URL('../src/shared/business-number.ts', import.meta.url)}'`)
  .replace('from \'./status.ts\'', `from '${new URL('../src/modules/generations/status.ts', import.meta.url)}'`)
  .replace("import SmoothProgress from '../../components/SmoothProgress.vue';", 'const SmoothProgress = {};')
const { default: component } = await import(`data:text/javascript,${encodeURIComponent(linked)}`)
const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
function mount(options = {}) {
  const task = reactive({ status: 'running', created_at: new Date(Date.now() - 65000).toISOString(), ...options })
  const app = renderer.createApp({ ...component, render: () => null }, { task })
  return { task, app, view: app.mount({}).$.setupState }
}

test('only supplied valid percentages produce determinate generation progress', () => {
  const { app, task, view } = mount()
  try {
    assert.equal(view.percent, undefined)
    assert.equal(view.label, '处理中')
    assert.equal(view.showBar, true)
    assert.match(view.elapsed, /^已等待 1 分 \d+ 秒$/)
    for (const value of [0, 45, 99.5, 100]) {
      task.progress = { percent: value }
      assert.equal(view.percent, value)
    }
    for (const value of [-1, 101, NaN, Infinity, '45', null]) {
      task.progress = { percent: value }
      assert.equal(view.percent, undefined)
    }
    assert.match(descriptor.template.content, /\{\{ formatBusinessPercent\(percent\) \}\}/)
    assert.match(descriptor.template.content, /<SmoothProgress[^>]*:percent="percent"[^>]*:label="label"/)
  } finally { app.unmount() }
})

test('phases and terminal states take precedence over stale upstream percentages', () => {
  const { app, task, view } = mount({ progress: { percent: 42, stage: 'queued' } })
  try {
    assert.equal(view.label, '处理中')
    task.progress.stage = 'fetching_result'
    assert.equal(view.label, '正在获取结果')
    task.progress = { stage: 'reconciling', percent: 100 }
    assert.equal(view.label, '正在确认结果')
    assert.equal(view.resultReady, false)
    assert.equal(view.percent, undefined)
    assert.equal(view.showBar, true)
    assert.match(view.elapsed, /^已等待 /)
    task.status = 'submit_unknown'
    assert.equal(view.label, '提交待确认')
    task.status = 'settlement_pending'
    assert.equal(view.label, '等待交付')
    assert.equal(view.percent, undefined, 'settlement pending alone does not establish a legacy delivery')
    assert.match(view.elapsed, /^已等待 /)
    task.status = 'succeeded'
    assert.equal(view.label, '已完成')
    assert.equal(view.percent, 100)
    task.status = 'failed'
    task.result_state = 'available'
    assert.equal(view.label, '失败')
    assert.equal(view.showBar, false)
    assert.equal(view.percent, undefined)
    assert.equal(view.elapsed, '')
    task.status = 'expired'
    assert.equal(view.label, '已过期')
    assert.equal(view.showBar, false)
    task.status = 'unknown-future-status'
    task.result_state = 'pending'
    assert.equal(view.label, '状态暂不可用')
    assert.equal(view.showBar, false)
  } finally { app.unmount() }
})

test('marked media splits generation and caching; only delivery reaches 100%', () => {
  const { app, task, view } = mount({ type: 'video', delivery_status: 'pending', progress: { stage: 'generating', cache_required: true, percent: 80 } })
  try {
    assert.equal(view.label, '正在生成')
    assert.equal(view.percent, 40)
    task.progress = { stage: 'caching_result', cache_required: true, percent: 0 }
    assert.equal(view.label, '正在缓存结果')
    assert.equal(view.percent, undefined)
    task.progress.percent = 60
    assert.equal(view.percent, 80)
    task.status = 'settlement_pending'
    assert.equal(view.percent, 80, 'settlement does not hide verified caching progress')
    task.status = 'succeeded'
    task.progress.percent = 100
    assert.equal(view.resultReady, false, 'a succeeded billing state is not media delivery')
    assert.equal(view.percent, 99.99)
    task.delivery_status = 'delivered'
    assert.equal(view.label, '已完成')
    assert.equal(view.percent, 100)
    task.status = 'failed'
    task.delivery_status = 'failed'
    assert.equal(view.label, '交付失败')
    assert.equal(view.percent, undefined)
    assert.equal(view.showBar, false)
  } finally { app.unmount() }
})

test('a cache retry remains indeterminate until new measured bytes arrive', () => {
  const { app, task, view } = mount({ type: 'image', delivery_status: 'pending', progress: { stage: 'caching_result', percent: 60 } })
  try {
    assert.equal(view.percent, 80)
    task.progress = { stage: 'caching_retry', percent: 60 }
    assert.equal(view.label, '正在重试下载')
    assert.equal(view.percent, undefined, 'stale bytes are not carried over')
    assert.equal(view.showBar, true)
    task.progress = { stage: 'caching_result', percent: 0 }
    assert.equal(view.label, '正在缓存结果')
    assert.equal(view.percent, undefined)
    task.progress = { stage: 'caching_result', percent: 24 }
    assert.equal(view.percent, 62)
    task.status = 'succeeded'
    task.progress = { stage: 'caching_retry' }
    assert.equal(view.label, '正在重试下载')
    assert.equal(view.showBar, true)
    task.delivery_status = 'delivered'
    assert.equal(view.label, '已完成')
    assert.equal(view.percent, 100)
  } finally { app.unmount() }
})

test('unknown cache size and legacy fetching never show a false cache percentage', () => {
  const { app, task, view } = mount({ type: 'image', progress: { stage: 'caching_result', cache_required: true } })
  try {
    assert.equal(view.label, '正在缓存结果')
    assert.equal(view.percent, undefined)
    assert.equal(view.showBar, true)
    task.progress = { stage: 'fetching_result', cache_required: true, percent: 100 }
    assert.equal(view.label, '正在缓存结果')
    assert.equal(view.percent, undefined)
    task.progress = { stage: 'generating', cache_required: false, percent: 80 }
    assert.equal(view.label, '处理中')
    assert.equal(view.percent, 80)
  } finally { app.unmount() }
})

test('waiting time uses creation time, hides invalid dates and releases its timer', t => {
  let tick, cleared
  t.mock.method(globalThis, 'setInterval', (callback, delay) => { tick = callback; assert.equal(delay, 1000); return 321 })
  t.mock.method(globalThis, 'clearInterval', id => { cleared = id })
  t.mock.method(Date, 'now', () => Date.parse('2026-12-19T00:00:00Z'))
  const { app, task, view } = mount({ created_at: '2026-12-18T22:58:00Z' })
  try {
    assert.equal(view.elapsed, '已等待 1 小时 2 分')
    task.created_at = 'invalid'
    assert.equal(view.elapsed, '')
    task.created_at = '2026-12-20T00:00:00Z'
    assert.equal(view.elapsed, '')
    task.created_at = '2026-12-19T00:00:00Z'
    t.mock.method(Date, 'now', () => Date.parse('2026-12-19T00:00:10Z'))
    tick()
    assert.equal(view.elapsed, '已等待 10 秒')
  } finally { app.unmount() }
  assert.equal(cleared, 321)
})

test('a posted bill does not finish a submission with an unconfirmed result', () => {
  const { app, task, view } = mount({ status: 'submit_unknown', progress: { percent: 100 } })
  try {
    task.settlement_status = 'settled'
    task.actual_charged_points = '1.500000'
    assert.equal(view.label, '提交待确认')
    assert.equal(view.resultReady, false)
    assert.equal(view.percent, undefined)
    task.delivery_status = 'unconfirmed'
    task.status = 'succeeded'
    assert.equal(view.label, '交付待确认')
    assert.equal(view.percent, undefined)
    task.status = 'settlement_pending'
    task.settlement_status = 'awaiting_bill'
    task.delivery_status = 'delivered'
    task.result_state = 'available'
    assert.equal(view.label, '已完成')
    assert.equal(view.percent, 100)
    task.status = 'failed'
    task.result_state = 'unavailable'
    task.delivery_status = 'closed'
    assert.match(view.label, /未交付/)
    assert.equal(view.showBar, false)
  } finally { app.unmount() }
})
