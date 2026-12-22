import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'

const vueSource = name => readFileSync(new URL(`../src/modules/${name}`, import.meta.url), 'utf8')
const { descriptor } = parse(vueSource('generations/GenerationParameters.vue'))
const script = compileScript(descriptor, { id: 'generation-parameters-test' }).content
const js = ts.transpileModule(script, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
const linked = js.replaceAll('from \'vue\'', `from '${import.meta.resolve('vue')}'`)
  .replace('from \'../../shared/business-number.ts\'', `from '${new URL('../src/shared/business-number.ts', import.meta.url)}'`)
const { default: component } = await import(`data:text/javascript,${encodeURIComponent(linked)}`)
const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })

function rows(type, details) {
  const app = renderer.createApp({ ...component, render: () => null }, { type, details })
  const { requestRows, observedRows } = app.mount({}).$.setupState
  app.unmount()
  return { request: Object.fromEntries(requestRows.map(row => [row.label, row.value])), observed: Object.fromEntries(observedRows.map(row => [row.label, row.value])) }
}

test('only explicit request settings render, separately from observed output', () => {
  assert.deepEqual(rows('video', { requested_resolution: '1080p', requested_fps: 60, reference_video_count: 1, video_resolution: { width: 1080, height: 1920 }, prompt: 'private' }), {
    request: { 分辨率: '1080p', 帧率: '60 FPS', 参考视频数量: '1' },
    observed: { 实际视频时长: undefined, 实际视频分辨率: '1080 × 1920 像素' },
  })
  assert.deepEqual(rows('image', { image_size: { width: 1200, height: 1500 } }), {
    request: {}, observed: { 实际图片尺寸: '1200 × 1500 像素' },
  })
  assert.deepEqual(rows('image', { requested_image_size: '1k', reference_image_count: 1, requested_image_format: 'png', input_tokens: 10, url: 'private' }).request, {
    尺寸: '1k', 参考图片数量: '1', 输出格式: 'PNG',
  })
  assert.match(descriptor.template.content, /暂无已记录的请求参数/)
})

test('usage and measured quantities use business formatting without changing raw settings', () => {
  assert.deepEqual(rows('text', { input_tokens: 12345, output_tokens: 1137 }).observed, {
    '输入 Token': '1.23万', '输出 Token': '1137',
  })
  assert.deepEqual(rows('video', { requested_resolution: '1080p', requested_fps: 103.257, actual_seconds: 0.000125 }), {
    request: { 分辨率: '1080p', 帧率: '103.26 FPS' },
    observed: { 实际视频时长: '0.000125 秒', 实际视频分辨率: undefined },
  })
})

test('the owner modal and operator drawer share the safe detail view', () => {
  assert.match(vueSource('user-generations/index.vue'), /<GenerationParameters[^>]*:details="generationDetails"/)
  const admin = vueSource('admin-generations/index.vue')
  assert.match(admin, /api\.adminMediaDetail\(task\.id, request\.signal\)/)
  assert.match(admin, /<GenerationParameters v-if="mediaDetail"[^>]*:details="mediaDetail\.details"/)
  assert.doesNotMatch(admin, /\bgeneration(Image|Video)\(/)
})
