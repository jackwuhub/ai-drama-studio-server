import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { ApiClient, ApiError } from '../src/api/client.ts'
import { createMockApi } from './fixtures/mock.ts'
import { canStartAnotherTest, operatorTestIssue, operatorTestProgress, pollOperatorTest, readOperatorTestAttempt, statusLabels, testMediaType } from '../src/modules/model-diagnostics/operator-test.ts'

const receipt = {
  id: 'test-id', model_id: 'configured/model', mode: 'image_to_video', status: 'succeeded',
  input: { prompt: 'A slow zoom', image: true }, media_ready: true,
  billing: { status: 'matched', consume_usd: '0.0034000', refund_usd: '0.0001000', net_usd: '0.0033000' },
}
const request = (model_id, mode) => ({ model_id, mode, template_version: 1, parameters: { prompt: 'A slow zoom' } })
const configuredOptions = (modes, template_version = 1) => ({ modes, template_version, capabilities: modes.map(id => ({
  id, label: id, parameters: [{ name: 'prompt', label: '提示词', type: 'text', required: true },
    { name: 'size', type: 'enum', options: ['small', 'large'] }, { name: 'stream', type: 'boolean', default: false }], inputs: [], rules: [],
})) })

test('candidate test sends current template and configured channel, without saving a model', async () => {
  const template = { schema_version: 1, model_id: 'demo-text', capabilities: [{
    id: 'text_chat', label: '对话', adapter: 'openai_chat', parameters: [{ name: 'prompt', label: '提示词', type: 'text', required: true }], inputs: [], rules: [],
  }] }
  const input = { model_id: template.model_id, mode: 'text_chat', candidate_channel: 'aicost', template, parameters: { prompt: 'ping' } }
  let requests = 0
  const client = new ApiClient('admin', async (url, opts) => {
    requests++
    assert.ok(url.endsWith('/admin/model-tests'))
    assert.deepEqual(JSON.parse(opts.body.get('request')), input)
    return Response.json({ ...receipt, unsaved_configuration: true })
  }, 'https://api.example.test', undefined, false)
  client.setToken('operator-token')
  assert.equal((await client.startOperatorModelTest(input, {}, 'candidate-once')).unsaved_configuration, true)
  assert.equal(requests, 1)
  const mock = createMockApi('admin')
  mock.setToken('operator-token')
  const before = await mock.upstreamOfferings()
  const result = await mock.startOperatorModelTest(input, {}, 'candidate-once')
  assert.equal(result.unsaved_configuration, true)
  assert.equal(result.connectivity_status, undefined)
  assert.deepEqual(await mock.upstreamOfferings(), before)
})

test('operator test submission, read-only recovery, status and media all use the operator bearer', async () => {
  const requests = []
  const client = new ApiClient('admin', async (url, opts) => {
    requests.push({ ...opts, url, headers: new Headers(opts.headers) })
    if (url.endsWith('options?model_id=configured%2Fmodel')) return Response.json(configuredOptions(['video_image_to_video']))
    if (url.endsWith('/url')) return Response.json({ url: 'https://assets.example.test/video.mp4' })
    if (opts.method === 'POST') throw new TypeError('connection lost after submit')
    return Response.json(receipt)
  }, 'https://api.example.test/gateway', undefined, false)
  client.setToken('operator-bearer')
  const signal = new AbortController().signal
  assert.deepEqual(await client.operatorModelTestOptions(receipt.model_id, signal), configuredOptions(['video_image_to_video']))
  const image = new File(['image'], 'reference.png', { type: 'image/png' })
  const another = new File(['image2'], 'second.png', { type: 'image/png' })
  const audio = new File(['audio'], 'voice.wav', { type: 'audio/wav' })
  const submission = request(receipt.model_id, 'video_image_to_video')
  await assert.rejects(client.startOperatorModelTest(submission, { first_frame: [image, another], audios: [audio] }, 'my attempt', signal), error => error instanceof ApiError && error.status === 0)
  assert.deepEqual(await client.operatorModelTestAttempt('my attempt', signal), receipt)
  assert.deepEqual(await client.operatorModelTest(receipt.id, signal), receipt)
  assert.equal((await client.operatorModelTestURL(receipt.id, signal)).url, 'https://assets.example.test/video.mp4')
  assert.deepEqual(requests.map(({ url, method }) => [url, method]), [
    ['https://api.example.test/gateway/api/v1/admin/model-tests/options?model_id=configured%2Fmodel', 'GET'],
    ['https://api.example.test/gateway/api/v1/admin/model-tests', 'POST'],
    ['https://api.example.test/gateway/api/v1/admin/model-tests?attempt_key=my+attempt', 'GET'],
    ['https://api.example.test/gateway/api/v1/admin/model-tests/test-id', 'GET'],
    ['https://api.example.test/gateway/api/v1/admin/model-tests/test-id/url', 'GET'],
  ])
  assert.equal(requests[0].cache, 'no-store')
  assert.ok(requests[1].body instanceof FormData)
  assert.deepEqual(JSON.parse(requests[1].body.get('request')), submission)
  assert.deepEqual(requests[1].body.getAll('first_frame').map(file => file.name), ['reference.png', 'second.png'])
  assert.equal(requests[1].body.get('audios').name, 'voice.wav')
  assert.equal(requests[1].headers.has('Content-Type'), false)
  assert.equal(requests[1].headers.get('Idempotency-Key'), 'my attempt')
  assert.equal(requests[2].headers.has('Idempotency-Key'), false)
  for (const request of requests) {
    assert.equal(request.headers.get('Authorization'), 'Bearer operator-bearer')
    assert.equal(request.headers.has('X-Validation-User-Session'), false)
    assert.equal(request.signal, signal)
  }
})

test('connectivity options and receipt carry route metadata without forwarding price data', async () => {
  const requests = []
  const route = { method: 'POST', path: '/v1/videos' }
  const options = { ...configuredOptions(['video_upscale']), routes: { video_upscale: route } }
  const client = new ApiClient('admin', async (url, opts) => {
    requests.push([url, opts])
    return Response.json(opts.method === 'GET' ? options : { ...receipt, route })
  }, 'https://api.example.test/gateway', undefined, false)
  client.setToken('operator-bearer')
  assert.deepEqual(await client.operatorModelTestOptions(receipt.model_id), options)
  const submission = request(receipt.model_id, 'video_upscale')
  const tested = await client.startOperatorModelTest({ ...submission, price_version_id: 'ignored-legacy-field' }, {}, 'attempt-key')
  assert.deepEqual(tested.route, route)
  assert.equal(tested.price_version_id, undefined)
  assert.match(requests[0][0], /model_id=configured%2Fmodel$/)
  assert.deepEqual(JSON.parse(requests[1][1].body.get('request')), submission)
})

test('real API preserves explicit false in text connectivity multipart metadata', async () => {
  const submission = { ...request('demo-text', 'text_chat'), stream: false }
  const client = new ApiClient('admin', async (_url, opts) => {
    assert.deepEqual(JSON.parse(opts.body.get('request')), submission)
    return Response.json({ stream: false })
  }, '', undefined, false)
  client.setToken('operator')
  assert.equal((await client.startOperatorModelTest(submission, {}, 'attempt')).stream, false)
})

test('diagnostic skill catalog is authenticated and only selected IDs are submitted', async () => {
  const stages = [{ id: 'outline', label: '故事大纲', option_kinds: ['story'] }]
  const selected = { stage: 'outline', option_ids: ['story.wuxia'] }
  const client = new ApiClient('admin', async (url, opts) => {
    assert.equal(new Headers(opts.headers).get('Authorization'), 'Bearer operator')
    if (opts.method === 'GET') {
      assert.match(url, /\/model-tests\/skill-options\?mode=text_chat&stage=outline$/)
      assert.equal(opts.cache, 'no-store')
      return Response.json({ stages, options: [{ id: 'story.wuxia', kind: 'story', label: '武侠' }] })
    }
    assert.deepEqual(JSON.parse(opts.body.get('request')).skill, selected)
    return Response.json({ skill_applied: true, media_ready: false })
  }, '', undefined, false)
  client.setToken('operator')
  assert.deepEqual((await client.operatorModelTestSkillOptions('text_chat', 'outline')).stages, stages)
  assert.equal((await client.startOperatorModelTest({ ...request('demo-text', 'text_chat'), skill: selected }, {}, 'attempt')).skill_applied, true)
  const saved = { key: 'attempt', mode: 'text_chat', templateVersion: 1, skillApplied: true }
  assert.deepEqual(readOperatorTestAttempt({ getItem: () => JSON.stringify(saved) }, 'key'), saved)
})

test('authenticated media URL rejects invalid addresses', async () => {
  let response = Response.json({ url: 'javascript:alert(1)' })
  const client = new ApiClient('admin', async () => response, '', undefined, false)
  await assert.rejects(client.operatorModelTestURL('a/b'), error => error instanceof ApiError && error.status === 401)
  client.setToken('operator')
  await assert.rejects(client.operatorModelTestURL('a/b'), /无效的测试结果地址/)
  response = Response.json({ url: '' })
  await assert.rejects(client.operatorModelTestURL('test-id'), /无效的测试结果地址/)
  response = Response.json({ url: 'https://assets.example.test/image.png' })
  assert.equal((await client.operatorModelTestURL('test-id')).url, 'https://assets.example.test/image.png')
})

test('generation is separate from billing, and ambiguous attempts never enable a new charge', () => {
  assert.ok(pollOperatorTest({ ...receipt, status: 'running' }))
  assert.ok(pollOperatorTest({ ...receipt, status: 'reconciling' }))
  assert.ok(pollOperatorTest({ ...receipt, billing: { status: 'pending' } }))
  assert.equal(canStartAnotherTest({ ...receipt, billing: { status: 'pending' } }), false)
  assert.equal(pollOperatorTest(receipt), false)
  assert.ok(canStartAnotherTest(receipt))
  assert.ok(canStartAnotherTest({ ...receipt, status: 'failed', billing: { status: 'unavailable' } }))
  assert.equal(canStartAnotherTest({ ...receipt, status: 'submit_unknown' }), true)
  assert.equal(canStartAnotherTest({ ...receipt, status: 'observation_pending' }), true)
  assert.equal(pollOperatorTest({ ...receipt, status: 'observation_pending', connectivity_status: 'unavailable' }), false)
  assert.equal(canStartAnotherTest(null), false)
  assert.equal(statusLabels.reconciling, '正在确认结果')
  assert.equal(testMediaType('text'), null)
  assert.equal(testMediaType('image_to_image'), 'image')
  assert.equal(testMediaType('image_to_video'), 'video')
  assert.equal(testMediaType('video_upscale'), 'video')
  assert.equal(testMediaType('text_responses'), null)
  assert.equal(testMediaType('image_generation'), 'image')
  assert.equal(testMediaType('video_to_video'), 'video')
  assert.equal(pollOperatorTest({ ...receipt, connectivity_status: 'pending' }), false)
  assert.equal(canStartAnotherTest({ ...receipt, connectivity_status: 'pending' }), true)
})

test('media progress uses the real upstream number or falls back to the current stage', () => {
  for (const mode of ['image_generation', 'video_image_to_video']) {
    const active = { ...receipt, mode, status: 'running', media_stage: 'queued' }
    assert.deepEqual(operatorTestProgress(mode, { ...active, progress_percent: 0 }, false), { label: '上游排队中', percent: 0 })
    assert.deepEqual(operatorTestProgress(mode, { ...active, media_stage: 'generating', progress_percent: 34.5 }, false), { label: '上游生成中', percent: 34.5 })
    assert.deepEqual(operatorTestProgress(mode, { ...active, media_stage: 'fetching_result', progress_percent: 100 }, false), { label: '正在读取并校验上游结果', percent: undefined })
    assert.deepEqual(operatorTestProgress(mode, { ...active, status: 'observation_pending', progress_percent: 100 }, false), { label: '上游已接收，结果待确认', percent: undefined })
    for (const value of [undefined, '55', NaN, 103, -1]) {
      assert.equal(operatorTestProgress(mode, { ...active, progress_percent: value }, false).percent, undefined)
    }
  }
})

test('test errors distinguish provider failures from uncertain submission and keep Skill private', () => {
  const failed = { ...receipt, status: 'failed', diagnostic: { code: 'UPSTREAM_TASK_FAILED', upstream_code: 'content_policy_violation' } }
  assert.match(operatorTestIssue(failed).description, /内容审核.*content_policy_violation/)
  assert.equal(operatorTestIssue({ ...failed, skill_applied: true, message: 'private' }).description, '')
  assert.equal(operatorTestIssue({ ...failed, skill_applied: true, message: 'private' }).message, '生成失败')
  const unknown = operatorTestIssue({ ...receipt, status: 'submit_unknown', diagnostic: { code: 'SUBMIT_HTTP_ERROR', upstream_http_status: 429, upstream_code: 'private' } })
  assert.equal(unknown.type, 'warning')
  assert.match(unknown.description, /上游 HTTP 429/)
  assert.doesNotMatch(unknown.description, /private/)
})

test('a persisted receipt key survives modal remount even before an id is known', () => {
  const storage = new Map()
  const session = { getItem: key => storage.get(key) ?? null }
  const key = 'operator-test:operator:model'
  assert.equal(readOperatorTestAttempt(session, key), null)
  storage.set(key, JSON.stringify({ key: 'idempotency-key', mode: 'text' }))
  assert.deepEqual(readOperatorTestAttempt(session, key), { key: 'idempotency-key', mode: 'text' })
  storage.set(key, JSON.stringify({ key: 'idempotency-key', mode: 'text', id: 'known-id' }))
  assert.deepEqual(readOperatorTestAttempt(session, key), { key: 'idempotency-key', mode: 'text', id: 'known-id' })
  storage.set(key, JSON.stringify({ key: 'idempotency-key', mode: 'bogus' }))
  assert.throws(() => readOperatorTestAttempt(session, key))
  storage.set(key, JSON.stringify({ key: 'idempotency-key', mode: 'video_upscale', priceVersionId: 'saved-price' }))
  assert.deepEqual(readOperatorTestAttempt(session, key), { key: 'idempotency-key', mode: 'video_upscale', priceVersionId: 'saved-price' })
  storage.set(key, JSON.stringify({ key: 'idempotency-key', mode: 'text_responses', templateVersion: 5 }))
  assert.deepEqual(readOperatorTestAttempt(session, key), { key: 'idempotency-key', mode: 'text_responses', templateVersion: 5 })
  storage.set(key, JSON.stringify({ key: 'idempotency-key', mode: 'text_responses', templateVersion: 0 }))
  assert.throws(() => readOperatorTestAttempt(session, key))
})

test('test actions can be embedded in the configuration tab or used in a standalone dialog', () => {
  const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
  const source = read('../src/modules/model-diagnostics/OperatorModelTestModal.vue')
  const dialog = read('../src/modules/model-diagnostics/OperatorModelTestDialog.vue')
  const owner = read('../src/modules/model-diagnostics/ModelOperationsPage.vue')
  assert.match(source, /defineExpose\(\{ hasAttempt, showStart, startDisabled, showReload, canRetest, retestDisabled, startTest, prepareAnother, reloadOptions \}\)/)
  assert.doesNotMatch(source, /<footer/)
  assert.match(dialog, /<template #footer>[\s\S]*@click="controls.startTest"[\s\S]*@click="controls.prepareAnother"/)
  assert.match(owner, /<OperatorModelTestModal[\s\S]*:editing-template="testTemplate"[\s\S]*embedded current-only/)
  assert.match(source, /v-if="embedded && \(showStart \|\| canRetest\)"[\s\S]*@click="startTest"[\s\S]*@click="prepareAnother"/)
  assert.doesNotMatch(source, /\.operator-test pre \{[^}]*(?:overflow:|max-height:)/)
})

test('test panel renders real receipt fields and provides only read-only ambiguous recovery', () => {
  const source = readFileSync(new URL('../src/modules/model-diagnostics/OperatorModelTestModal.vue', import.meta.url), 'utf8')
  assert.doesNotMatch(source, /<a-modal\b/)
  assert.match(source, /不会保存配置或改变上架状态/)
  assert.doesNotMatch(source, /连通性记录尚未确认|readinessChanged/)
  assert.match(source, /开始测试会发起真实上游请求/)
  assert.doesNotMatch(source, /费用|账单|消费|退款|净额|价[格钱]|USD/)
  assert.doesNotMatch(source, /测试用户账号|测试用户密码|oneClickModelValidation/)
  assert.match(source, /persist\(current\)[\s\S]*api\.startOperatorModelTest\(/)
  assert.match(source, /current\.id \? await props\.state\.api\.operatorModelTest\(current\.id, signal\) : await props\.state\.api\.operatorModelTestAttempt\(current\.key, signal\)/)
  assert.equal(source.match(/api\.startOperatorModelTest\(/g).length, 1)
  assert.match(source, /class="test-stage" role="status"[\s\S]*<SmoothProgress v-if="isRunning \|\| test\?\.status === 'succeeded'"[^>]*:percent="test\?\.status === 'succeeded' \? 100 : progress\.percent"/)
  assert.match(source, /v-if="issue"[^>]*:message="issue\.message" :description="issue\.description \|\| undefined"/)
  assert.match(source, /\{\{ progress\.label \}\}/)
  assert.match(source, /<CapabilityFields[^>]*:capability="capability"/)
  assert.match(source, /v-if="textMode && nonStreamingOnly"[^>]*>[^<]*非流式[^<]*<\/p>[\s\S]*v-else-if="textMode"[^>]*>[\s\S]*?<a-switch[^>]*v-model:checked="stream"/)
  assert.match(source, /将测试的接口：<code>\{\{ selectedRoute.method \}\} \{\{ selectedRoute.path \}\}/)
  assert.match(source, /label="实际测试接口"><code>\{\{ test.route.method \}\} \{\{ test.route.path \}\}/)
  assert.doesNotMatch(source, /operator-model-test-scope|其他售价版本/)
  assert.doesNotMatch(source, /<strong v-else-if="!blocker && !attempt && capability">/)
  assert.doesNotMatch(source, /FixtureUrl|固定样例/)
  assert.match(source, /<pre>\{\{ test\.text \}\}<\/pre>/)
  assert.match(source, /operatorModelTestURL\(current\.id/)
  assert.doesNotMatch(source, /URL\.createObjectURL|URL\.revokeObjectURL/)
  assert.match(source, /<video v-if="mediaUrl && mediaType === 'video'" :src="mediaUrl" controls/)
})

async function loadTestModal() {
  const url = new URL('../src/modules/model-diagnostics/OperatorModelTestModal.vue', import.meta.url)
  const { descriptor } = parse(readFileSync(url, 'utf8'))
  const script = compileScript(descriptor, { id: 'operator-picture-test' }).content
  const js = ts.transpileModule(script, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const linked = js.replace(/from ['"](vue|\.\.?\/[^'"]+)['"]/g, (_, name) =>
    `from ${JSON.stringify(name === 'vue' ? import.meta.resolve(name) : name.endsWith('.vue') ? 'data:text/javascript,export default {}' : new URL(`${name}.ts`, url).href)}`)
  const { default: component } = await import(`data:text/javascript,${encodeURIComponent(linked)}`)
  const renderer = createRenderer({ createComment: () => ({}), insert: () => {}, remove: () => {} })
  return { component, renderer }
}

test('picture modal uses the saved template and reads only its local receipt after submission', async () => {
  const { component, renderer } = await loadTestModal()
  const modelId = 'catalog/image'
  const editRoute = { method: 'POST', path: '/v1beta/models/catalog%2Fimage:generateContent' }
  const generationRoute = { method: 'POST', path: '/v1/images/generations' }
  const result = { ...receipt, model_id: modelId, mode: 'image_generation', media_ready: false, template_version: 2, route: generationRoute }
  const requests = [], readinessChanges = [], storage = new Map()
  const state = { profile: { id: 'operator' }, explain: error => error.message, api: {
    async operatorModelTestOptions(model, ...args) {
      assert.equal(args.length, 1)
      requests.push(['options', model]); return { ...configuredOptions(['text_chat', 'image_generation', 'image_edit'], 2), routes: { image_edit: editRoute, image_generation: generationRoute } }
    },
    async startOperatorModelTest(submission, files, key) {
      requests.push(['submit', submission, files]); assert.deepEqual(JSON.parse([...storage.values()][0]), { key, mode: submission.mode, templateVersion: submission.template_version }); return { ...result, status: 'running', billing: { status: 'pending' } }
    },
    async operatorModelTest(id) { requests.push(['status', id]); return result },
  } }
  const prior = globalThis.window
  globalThis.window = { sessionStorage: {
    getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key),
  } }
  const mount = () => {
    const app = renderer.createApp({ ...component, render: () => null }, { state, modelId, blocker: '', preferredMode: 'image_to_image',
      onReadinessChanged: () => readinessChanges.push('refresh') })
    return [app, app.mount({}).$.setupState]
  }
  let app, modal
  try {
    ;[app, modal] = mount()
    await new Promise(setImmediate)
    assert.deepEqual(requests, [['options', modelId]])
    assert.deepEqual(readinessChanges, [])
    assert.deepEqual(modal.modes, ['image_generation', 'image_edit'])
    assert.equal(modal.mode, 'image_edit')
    assert.deepEqual(modal.selectedRoute, editRoute)
    assert.deepEqual(modal.values, { stream: false })
    await modal.startTest()
    assert.match(modal.inputError, /提示词/)
    modal.setValue('prompt', 'initial input')
    modal.setFiles('images', [new File(['test'], 'reference.png', { type: 'image/png' })])
    modal.mode = 'image_generation'
    assert.equal(modal.mode, 'image_generation')
    assert.deepEqual(modal.selectedRoute, generationRoute)
    assert.deepEqual(modal.files, {})
    assert.deepEqual(modal.values, { stream: false })
    modal.setValue('prompt', 'test of saved template')
    await Promise.all([modal.startTest(), modal.startTest()])
    assert.equal(modal.test.status, 'running')
    assert.deepEqual(modal.test.route, generationRoute)
    assert.deepEqual(readinessChanges, [])
    await modal.checkTest(true)
    assert.equal(modal.test.status, 'succeeded')
    await modal.checkTest(true)
    assert.deepEqual(readinessChanges, [])
    app.unmount()
    ;[app, modal] = mount()
    await new Promise(setImmediate)
    assert.equal(modal.test.id, result.id)
    assert.deepEqual(requests.map(item => item[0]), ['options', 'submit', 'status', 'status', 'status', 'options'])
    assert.deepEqual(requests[1], ['submit', { model_id: modelId, mode: 'image_generation', template_version: 2,
      parameters: { prompt: 'test of saved template', stream: false } }, {}])
  } finally {
    app?.unmount()
    if (prior === undefined) delete globalThis.window
    else globalThis.window = prior
  }
})

test('current-only modal ignores finished history and submits the latest editing template', async () => {
  const { component, renderer } = await loadTestModal()
  const modelId = 'mdl-current', storage = new Map(), submissions = []
  const template = { schema_version: 1, model_id: modelId, capabilities: configuredOptions(['text_chat']).capabilities }
  const state = { explain: error => error.message, api: {
    async operatorModelTestOptions() { assert.fail('unrelated saved options should not replace current edits') },
    async operatorModelTest(id) { return { ...receipt, id, model_id: modelId, mode: 'text_chat', stream: true, media_ready: false, unsaved_configuration: true } },
    async startOperatorModelTest(request) {
      submissions.push(request)
      return { ...receipt, model_id: modelId, mode: 'text_chat', stream: request.stream, media_ready: false, unsaved_configuration: true }
    },
  } }
  const prior = globalThis.window
  storage.set(`drama-studio:operator-model-test:${JSON.stringify([false, null, modelId])}`, JSON.stringify({ key: 'old-key', id: 'old-id', mode: 'text_chat', stream: true, unsavedConfiguration: true }))
  globalThis.window = { sessionStorage: { getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key) } }
  const app = renderer.createApp({ ...component, render: () => null }, { state, modelId, blocker: '', editingTemplate: template, currentOnly: true })
  try {
    const modal = app.mount({}).$.setupState
    await new Promise(setImmediate)
    assert.equal(modal.test, null)
    assert.equal(modal.attempt, null)
    assert.equal(modal.textMode, true)
    assert.equal(modal.stream, true)
    modal.setValue('prompt', 'edited prompt')
    await Promise.all([modal.startTest(), modal.startTest()])
    assert.equal(submissions.length, 1)
    assert.equal(submissions[0].template_version, undefined)
    assert.equal(submissions[0].stream, true)
    assert.deepEqual(submissions[0].template, template)
    assert.equal(modal.test?.unsaved_configuration, true)
    const persisted = JSON.parse([...storage.values()][0])
    assert.deepEqual(Object.keys(persisted).sort(), ['id', 'key', 'mode', 'stream', 'unsavedConfiguration'])
  } finally {
    app.unmount()
    if (prior === undefined) delete globalThis.window
    else globalThis.window = prior
  }
})

test('optional Skill selection resets on mode change and keeps only a marker in the receipt', async () => {
  const { component, renderer } = await loadTestModal()
  const modelId = 'mdl-skill', storage = new Map(), submissions = [], lookups = []
  const textStage = { id: 'outline', label: '故事大纲', option_kinds: ['story'] }
  const imageStage = { id: 'asset_prompt', label: '资产图提示词', option_kinds: [], asset_kinds: ['scene'] }
  const state = { explain: error => error.message, api: {
    async operatorModelTestOptions() { return configuredOptions(['text_chat', 'video_generation', 'image_generation', 'video_upscale']) },
    async operatorModelTestSkillOptions(mode, stage) {
      lookups.push([mode, stage])
      return mode === 'text_chat' ? { stages: [textStage], options: [{ id: 'story.wuxia', kind: 'story', label: '武侠' }] }
        : { stages: [imageStage], options: [] }
    },
    async startOperatorModelTest(body) {
      submissions.push(body)
      return { id: 'skill-only', model_id: modelId, mode: body.mode, template_version: 1, status: 'succeeded', skill_applied: true,
        media_ready: false, billing: { status: 'unavailable' } }
    },
    async operatorModelTestURL() { assert.fail('private media must not be requested') },
  } }
  const prior = globalThis.window
  globalThis.window = { sessionStorage: { getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value) } }
  const app = renderer.createApp({ ...component, render: () => null }, { state, modelId, blocker: '' })
  try {
    const modal = app.mount({}).$.setupState
    await new Promise(setImmediate)
    assert.equal(lookups.length, 0)
    modal.skillEnabled = true
    modal.skillStage = 'outline'
    await new Promise(setImmediate)
    modal.skillPicks.story = 'story.wuxia'
    modal.mode = 'video_generation'
    assert.equal(modal.canApplySkill, true)
    modal.skillEnabled = true
    await new Promise(setImmediate)
    assert.ok(lookups.some(([mode]) => mode === 'video_generation'))
    modal.mode = 'video_upscale'
    assert.equal(modal.canApplySkill, false)
    modal.mode = 'image_generation'
    assert.equal(modal.skillEnabled, false)
    assert.equal(modal.skillStage, undefined)
    assert.deepEqual(modal.skillPicks, {})
    modal.skillEnabled = true
    modal.skillStage = 'asset_prompt'
    await new Promise(setImmediate)
    modal.setValue('prompt', 'illustrate the scene')
    await modal.startTest()
    assert.match(modal.inputError, /资产类型/)
    assert.equal(submissions.length, 0)
    modal.skillAsset = 'scene'
    await modal.startTest()
    assert.deepEqual(submissions[0].skill, { stage: 'asset_prompt', asset_kind: 'scene' })
    assert.equal(modal.test?.skill_applied, true)
    const local = JSON.parse([...storage.values()][0])
    assert.equal(local.skillApplied, true)
    assert.deepEqual(Object.keys(local).sort(), ['id', 'key', 'mode', 'skillApplied', 'templateVersion'])
  } finally {
    app.unmount()
    if (prior === undefined) delete globalThis.window
    else globalThis.window = prior
  }
})

test('saved text connectivity does not show a legacy required image upload', async () => {
  const { component, renderer } = await loadTestModal()
  const options = configuredOptions(['text_chat'])
  options.capabilities[0].inputs = [{ name: 'images', label: '参考图片', required: true, max_count: 1, max_bytes: 1024, mime_types: ['image/png'] }]
  options.capabilities[0].rules = [{ type: 'requires', fields: ['prompt', 'images'] }]
  const prior = globalThis.window
  globalThis.window = { sessionStorage: { getItem: () => null } }
  const state = { explain: error => error.message, api: { operatorModelTestOptions: async () => options } }
  const app = renderer.createApp({ ...component, render: () => null }, { state, modelId: 'legacy-chat', blocker: '' })
  try {
    const modal = app.mount({}).$.setupState
    await new Promise(setImmediate)
    assert.equal(modal.mode, 'text_chat')
    assert.deepEqual(modal.capability.inputs, [])
    assert.deepEqual(modal.capability.rules, [])
  } finally {
    app.unmount()
    if (prior === undefined) delete globalThis.window
    else globalThis.window = prior
  }
})

test('saved Gemini connectivity can disable streaming and recover the exact attempt', async () => {
  const { component, renderer } = await loadTestModal()
  const modelId = 'gemini-fixture', storage = new Map(), submissions = []
  const streamPath = '/v1beta/models/gemini-fixture:streamGenerateContent?alt=sse'
  const path = '/v1beta/models/gemini-fixture:generateContent'
  const result = { ...receipt, model_id: modelId, mode: 'text_gemini', template_version: 1, media_ready: false,
    stream: false, route: { method: 'POST', path } }
  const state = { explain: error => error.message, api: {
    async operatorModelTestOptions() {
      return { ...configuredOptions(['text_gemini']), routes: { text_gemini: { method: 'POST', path: streamPath } } }
    },
    async startOperatorModelTest(request) { submissions.push(request); return result },
    async operatorModelTest(id) { assert.equal(id, result.id); return result },
  } }
  const prior = globalThis.window
  globalThis.window = { sessionStorage: { getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value) } }
  const mount = () => {
    const app = renderer.createApp({ ...component, render: () => null }, { state, modelId, blocker: '' })
    return [app, app.mount({}).$.setupState]
  }
  let app, modal
  try {
    ;[app, modal] = mount()
    await new Promise(setImmediate)
    assert.equal(modal.selectedRoute.path, streamPath)
    modal.stream = false
    assert.equal(modal.selectedRoute.path, path)
    modal.setValue('prompt', 'fixture')
    await modal.startTest()
    assert.equal(submissions[0].stream, false)
    assert.equal(modal.test.route.path, path)
    app.unmount()
    ;[app, modal] = mount()
    await new Promise(setImmediate)
    assert.equal(modal.attempt.stream, false)
    assert.equal(modal.test.stream, false)
    assert.equal(submissions.length, 1)
  } finally {
    app?.unmount()
    if (prior === undefined) delete globalThis.window
    else globalThis.window = prior
  }
})

test('legacy price-bound attempt still polls the original receipt without sending a new test', async () => {
  const { component, renderer } = await loadTestModal()
  const legacy = { ...receipt, price_version_id: 'legacy-price', media_ready: false }
  const state = { explain: error => error.message, api: {
    async operatorModelTestAttempt(key) { assert.equal(key, 'legacy-key'); return legacy },
    async operatorModelTestOptions() { return configuredOptions(['video_image_to_video']) },
    async startOperatorModelTest() { assert.fail('must not create another test') },
  } }
  const prior = globalThis.window
  let saved = JSON.stringify({ key: 'legacy-key', mode: legacy.mode, priceVersionId: legacy.price_version_id })
  globalThis.window = { sessionStorage: { getItem: () => saved, setItem: (_, value) => { saved = value } } }
  const app = renderer.createApp({ ...component, render: () => null }, { state, modelId: legacy.model_id, blocker: '' })
  try {
    const modal = app.mount({}).$.setupState
    await new Promise(setImmediate)
    assert.deepEqual(modal.test, legacy)
    assert.equal(modal.error, '')
    assert.equal(JSON.parse(saved).id, legacy.id)
  } finally {
    app.unmount()
    if (prior === undefined) delete globalThis.window
    else globalThis.window = prior
  }
})

test('switching saved probes to offering UUID still recovers the prior internal-ID receipt', async () => {
  const { component, renderer } = await loadTestModal()
  const offeringID = '11111111-1111-4111-8111-111111111111'
  const legacy = { ...receipt, status: 'running', media_ready: false }
  const oldKey = `drama-studio:operator-model-test:${JSON.stringify([false, null, legacy.model_id])}`
  const state = { explain: error => error.message, api: {
    async operatorModelTest(id) { assert.equal(id, legacy.id); return legacy },
    async startOperatorModelTest() { assert.fail('must not resubmit an existing test') },
  } }
  const previousWindow = globalThis.window
  const storage = new Map([[oldKey, JSON.stringify({ key: 'old-key', mode: legacy.mode, id: legacy.id })]])
  globalThis.window = { sessionStorage: { getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key) } }
  const app = renderer.createApp({ ...component, render: () => null }, { state, modelId: offeringID, legacyModelId: legacy.model_id, blocker: '', currentOnly: true })
  try {
    const modal = app.mount({}).$.setupState
    await new Promise(setImmediate)
    assert.deepEqual(modal.test, legacy)
    assert.equal(modal.error, '')
  } finally {
    app.unmount()
    if (previousWindow === undefined) delete globalThis.window
    else globalThis.window = previousWindow
  }
})

test('unresolved media is observed automatically and retest returns to the form without another POST', async () => {
  const { component, renderer } = await loadTestModal()
  const results = ['observation_pending', 'submit_unknown']
  const calls = []
  const state = { explain: error => error.message, api: {
    async operatorModelTest(id) {
      calls.push(id)
      return { ...receipt, status: results[0], media_ready: false, connectivity_status: 'unavailable' }
    },
    async operatorModelTestOptions() { return configuredOptions(['video_image_to_video']) },
    async startOperatorModelTest() { assert.fail('must not repost an unresolved test') },
  } }
  const prior = globalThis.window
  const saved = JSON.stringify({ key: 'original-key', mode: receipt.mode, id: receipt.id })
  let clears = 0
  globalThis.window = { sessionStorage: { getItem: () => saved, removeItem: () => { clears++ } } }
  try {
    while (results.length) {
      const app = renderer.createApp({ ...component, render: () => null }, { state, modelId: receipt.model_id, blocker: '' })
      try {
        const modal = app.mount({}).$.setupState
        await new Promise(setImmediate)
        assert.equal(modal.test.status, results[0])
        assert.equal(modal.isRunning, false)
        assert.equal(modal.canRetest, true)
        await modal.startTest()
        modal.prepareAnother()
        assert.equal(modal.attempt, null)
        assert.equal(modal.test, null)
      } finally { app.unmount() }
      results.shift()
    }
    assert.deepEqual(calls, [receipt.id, receipt.id])
    assert.equal(clears, 2)
  } finally {
    if (prior === undefined) delete globalThis.window
    else globalThis.window = prior
  }
})

test('stopping the automatic wait permits a fresh form without resubmitting a running test', async () => {
  const { component, renderer } = await loadTestModal()
  const state = { explain: error => error.message, api: {
    async operatorModelTest() { return { ...receipt, status: 'running', media_ready: false } },
    async operatorModelTestOptions() { return configuredOptions(['video_image_to_video']) },
    async startOperatorModelTest() { assert.fail('returning to the form must not submit') },
  } }
  const prior = globalThis.window
  let saved = JSON.stringify({ key: 'original-key', mode: receipt.mode, id: receipt.id })
  globalThis.window = { sessionStorage: { getItem: () => saved, removeItem: () => { saved = null } } }
  const app = renderer.createApp({ ...component, render: () => null }, { state, modelId: receipt.model_id, blocker: '' })
  try {
    const modal = app.mount({}).$.setupState
    await new Promise(setImmediate)
    assert.equal(modal.canRetest, false)
    modal.pollPaused = true
    assert.equal(modal.canRetest, true)
    modal.prepareAnother()
    assert.equal(saved, null)
    assert.equal(modal.attempt, null)
    assert.equal(modal.pollPaused, false)
  } finally {
    app.unmount()
    if (prior === undefined) delete globalThis.window
    else globalThis.window = prior
  }
})

test('validation rejection clears unmounted files, and stale template rejection reloads without resubmitting', async () => {
  const { component, renderer } = await loadTestModal()
  const storage = new Map()
  let version = 0
  const submissions = []
  const state = { explain: error => error.message, api: {
    async operatorModelTestOptions() {
      const options = configuredOptions(['video_generation'], ++version)
      options.capabilities[0].inputs = [{ name: 'images', label: '参考图', max_count: 1, max_bytes: 1024, mime_types: ['image/png'] }]
      return options
    },
    async startOperatorModelTest(_request, files) {
      submissions.push(files)
      if (submissions.length === 1) throw new ApiError('请修改表单', 422, 'MODEL_TEST_INPUT_INVALID')
      throw new ApiError('模板已变更', 409, 'MODEL_TEST_TEMPLATE_UNAVAILABLE')
    },
  } }
  const prior = globalThis.window
  globalThis.window = { sessionStorage: {
    getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key),
  } }
  const app = renderer.createApp({ ...component, render: () => null }, { state, modelId: 'demo-text', blocker: '' })
  try {
    const modal = app.mount({}).$.setupState
    await new Promise(setImmediate)
    assert.equal(modal.templateVersion, 1)
    modal.setValue('prompt', 'First test')
    modal.setFiles('images', [new File(['test'], 'reference.png', { type: 'image/png' })])
    await modal.startTest()
    assert.deepEqual(modal.files, {})
    assert.equal(modal.values.prompt, 'First test')
    assert.equal(submissions[0].images[0].name, 'reference.png')
    assert.equal(modal.attempt, null)
    await modal.startTest()
    await new Promise(setImmediate)
    assert.equal(modal.attempt, null)
    assert.equal(storage.size, 0)
    assert.equal(submissions.length, 2)
    assert.deepEqual(submissions[1], {})
    assert.equal(modal.templateVersion, 2)
    assert.deepEqual(modal.values, { stream: false })
  } finally {
    app.unmount()
    if (prior === undefined) delete globalThis.window
    else globalThis.window = prior
  }
})

test('mock tests run independently of price and do not gate model listing', async () => {
  const user = createMockApi('user')
  const api = createMockApi('admin')
  const model = 'demo-text'
  user.setToken('mock-user')
  await assert.rejects(user.operatorModelTestOptions(model), error => error.status === 401)
  api.setToken('mock-admin')
  const draft = (await api.upstreamOfferings()).items.find(offering => offering.public_model_id === model)
  const options = await api.operatorModelTestOptions(model)
  assert.deepEqual(options.modes, ['text_chat'])
  assert.equal(options.template_version, 1)
  assert.equal(options.capabilities[0].parameters[0].name, 'prompt')
  const wallet = await api.wallet()
  const generationCount = (await api.generations()).items.length
  await api.setUpstreamOfferingEnabled(draft.offering_id, true)
  assert.ok((await api.publicModels()).items.some(item => item.id === model))
  await api.setUpstreamOfferingEnabled(draft.offering_id, false)
  const submission = request(model, 'text_chat')
  const tested = await api.startOperatorModelTest(submission, {}, 'attempt')
  assert.equal(tested.status, 'succeeded')
  assert.equal(tested.stream, true)
  assert.equal(tested.connectivity_status, undefined)
  assert.equal(tested.price_version_id, undefined)
  assert.deepEqual(tested.route, { method: 'POST', path: '/v1/chat/completions' })
  assert.equal(tested.template_version, 1)
  assert.match(tested.text, /未调用上游/)
  assert.deepEqual(await api.operatorModelTestAttempt('attempt'), tested)
  assert.deepEqual(await api.operatorModelTest(tested.id), tested)
  assert.deepEqual(await api.startOperatorModelTest(submission, {}, 'attempt'), tested)
  assert.deepEqual(await api.startOperatorModelTest({ ...submission, stream: true }, {}, 'attempt'), tested)
  await assert.rejects(api.startOperatorModelTest({ ...submission, stream: false }, {}, 'attempt'), error => error.status === 409)
  assert.equal((await api.startOperatorModelTest({ ...submission, stream: false }, {}, 'json-attempt')).stream, false)
  await assert.rejects(api.startOperatorModelTest({ ...submission, parameters: { prompt: 'Different' } }, {}, 'attempt'), error => error.status === 409)
  await assert.rejects(api.startOperatorModelTest({ ...submission, template_version: 99 }, {}, 'stale'), { code: 'MODEL_TEST_TEMPLATE_UNAVAILABLE' })
  assert.ok(!(await api.publicModels()).items.some(item => item.id === model))
  await api.setUpstreamOfferingEnabled(draft.offering_id, true)
  const liveTest = await api.startOperatorModelTest(request(model, 'text_chat'), {}, 'published-test')
  assert.equal(liveTest.status, 'succeeded')
  assert.equal(liveTest.connectivity_status, undefined)
  const imageModel = 'demo-image'
  assert.ok((await api.upstreamOfferings()).items.every(item => item.model_id !== imageModel || item.status === 'draft'))
  assert.deepEqual((await api.operatorModelTestOptions(imageModel)).modes, ['image_generation', 'image_edit'])
  await assert.rejects(api.startOperatorModelTest(request(imageModel, 'image_edit'), {}, 'missing'), { code: 'MODEL_TEST_INPUT_INVALID' })
  const imageDraft = (await api.upstreamOfferings()).items.find(item => item.public_model_id === imageModel)
  for (const [mode, files, path] of [['image_edit', { images: [new File(['test'], 'reference.png', { type: 'image/png' })] }, '/v1/images/edits'], ['image_generation', {}, '/v1/images/generations']]) {
    const receipt = await api.startOperatorModelTest(request(imageModel, mode), files, `${mode}-attempt`)
    assert.equal(receipt.model_id, imageModel)
    assert.equal(receipt.mode, mode)
    assert.equal(receipt.price_version_id, undefined)
    assert.deepEqual(receipt.route, { method: 'POST', path })
    assert.equal(receipt.media_ready, true)
    assert.equal(receipt.input, undefined)
    assert.deepEqual(await api.operatorModelTestAttempt(`${mode}-attempt`), receipt)
    if (mode === 'image_edit') await api.setUpstreamOfferingEnabled(imageDraft.offering_id, true)
  }
  await api.setUpstreamOfferingEnabled(imageDraft.offering_id, true)
  await assert.rejects(api.startOperatorModelTest(request('gpt-image-2', 'image_edit'), {}, 'unsupported'), error => error.status === 422)
  const videoOptions = await api.operatorModelTestOptions('demo-video')
  assert.deepEqual(videoOptions.modes, ['video_generation'])
  assert.equal(videoOptions.capabilities[0].label, '视频生成')
  assert.deepEqual(videoOptions.capabilities[0].inputs.map(({ name, required }) => [name, required]), [['images', false]])
  for (const [key, files] of [['video-text', {}], ['video-image', { images: [new File(['test'], 'reference.png', { type: 'image/png' })] }]]) {
    const result = await api.startOperatorModelTest(request('demo-video', 'video_generation'), files, key)
    assert.equal(result.mode, 'video_generation')
    assert.deepEqual(result.route, { method: 'POST', path: '/v1/videos' })
  }
  assert.deepEqual(await api.wallet(), wallet)
  assert.equal((await api.generations()).items.length, generationCount)
})
