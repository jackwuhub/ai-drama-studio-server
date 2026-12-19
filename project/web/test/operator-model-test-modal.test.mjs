import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { ApiClient, ApiError } from '../src/api/client.ts'
import { canStartAnotherTest, pollOperatorTest, readOperatorTestAttempt, statusLabels, testMediaType } from '../src/modules/model-diagnostics/operator-test.ts'

const receipt = {
  id: 'test-id', model_id: 'configured/model', mode: 'image_to_video', status: 'succeeded',
  input: { prompt: 'A slow zoom', image: true }, media_ready: true,
  billing: { status: 'matched', consume_usd: '0.0034000', refund_usd: '0.0001000', net_usd: '0.0033000' },
}

test('operator test submission, read-only recovery, status and media all use the operator bearer', async () => {
  const requests = []
  const client = new ApiClient('admin', async (url, opts) => {
    requests.push({ ...opts, url, headers: new Headers(opts.headers) })
    if (url.endsWith('options?model_id=configured%2Fmodel')) return Response.json({ modes: ['image_to_video'] })
    if (url.endsWith('/content')) return new Response('fixture-mp4', { headers: { 'Content-Type': 'video/mp4' } })
    if (opts.method === 'POST') throw new TypeError('connection lost after submit')
    return Response.json(receipt)
  }, 'https://api.example.test/gateway', undefined, false)
  client.setToken('operator-bearer')
  assert.equal(client.operatorModelTestImageFixtureUrl(), 'https://api.example.test/gateway/model-test-fixtures/image.png')
  const signal = new AbortController().signal
  assert.deepEqual(await client.operatorModelTestOptions(receipt.model_id, signal), { modes: ['image_to_video'] })
  await assert.rejects(client.startOperatorModelTest(receipt.model_id, receipt.mode, 'my attempt', signal), error => error instanceof ApiError && error.status === 0)
  assert.deepEqual(await client.operatorModelTestAttempt('my attempt', signal), receipt)
  assert.deepEqual(await client.operatorModelTest(receipt.id, signal), receipt)
  assert.equal((await client.operatorModelTestMedia(receipt.id, 'video', signal)).type, 'video/mp4')
  assert.deepEqual(requests.map(({ url, method }) => [url, method]), [
    ['https://api.example.test/gateway/api/v1/admin/model-tests/options?model_id=configured%2Fmodel', 'GET'],
    ['https://api.example.test/gateway/api/v1/admin/model-tests', 'POST'],
    ['https://api.example.test/gateway/api/v1/admin/model-tests?attempt_key=my+attempt', 'GET'],
    ['https://api.example.test/gateway/api/v1/admin/model-tests/test-id', 'GET'],
    ['https://api.example.test/gateway/api/v1/admin/model-tests/test-id/content', 'GET'],
  ])
  assert.deepEqual(JSON.parse(requests[1].body), { model_id: 'configured/model', mode: 'image_to_video' })
  assert.equal(requests[1].headers.get('Idempotency-Key'), 'my attempt')
  assert.equal(requests[2].headers.has('Idempotency-Key'), false)
  for (const request of requests) {
    assert.equal(request.headers.get('Authorization'), 'Bearer operator-bearer')
    assert.equal(request.headers.has('X-Validation-User-Session'), false)
    assert.equal(request.signal, signal)
  }
})

test('authenticated media fetch rejects wrong media kind and empty payload', async () => {
  let response = new Response('html', { headers: { 'Content-Type': 'text/html' } })
  const client = new ApiClient('admin', async () => response, '', undefined, false)
  await assert.rejects(client.operatorModelTestMedia('a/b', 'image'), error => error instanceof ApiError && error.status === 401)
  client.setToken('operator')
  await assert.rejects(client.operatorModelTestMedia('a/b', 'image'), /无效的测试结果文件/)
  response = new Response(null, { headers: { 'Content-Type': 'video/mp4' } })
  await assert.rejects(client.operatorModelTestMedia('test-id', 'video'), /无效的测试结果文件/)
  response = new Response('fixture-image', { headers: { 'Content-Type': 'image/png' } })
  assert.equal((await client.operatorModelTestMedia('test-id', 'image')).type, 'image/png')
})

test('generation is separate from billing, and ambiguous attempts never enable a new charge', () => {
  assert.ok(pollOperatorTest({ ...receipt, status: 'running' }))
  assert.ok(pollOperatorTest({ ...receipt, status: 'reconciling' }))
  assert.ok(pollOperatorTest({ ...receipt, billing: { status: 'pending' } }))
  assert.equal(canStartAnotherTest({ ...receipt, billing: { status: 'pending' } }), false)
  assert.equal(pollOperatorTest(receipt), false)
  assert.ok(canStartAnotherTest(receipt))
  assert.ok(canStartAnotherTest({ ...receipt, status: 'failed', billing: { status: 'unavailable' } }))
  assert.equal(canStartAnotherTest({ ...receipt, status: 'submit_unknown' }), false)
  assert.equal(canStartAnotherTest(null), false)
  assert.equal(statusLabels.reconciling, '正在确认结果')
  assert.equal(testMediaType('text'), null)
  assert.equal(testMediaType('image_to_image'), 'image')
  assert.equal(testMediaType('image_to_video'), 'video')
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
})

test('test modal renders real receipt fields and provides only read-only ambiguous recovery', () => {
  const source = readFileSync(new URL('../src/modules/model-diagnostics/OperatorModelTestModal.vue', import.meta.url), 'utf8')
  assert.match(source, /title="模型连通性测试"/)
  assert.match(source, /label="模型 ID">\s*<span[^>]+>\s*<ModelIcon :model-id="modelId" :upstream="icon" \/>\s*<span>\{\{ modelId \}\}<\/span>/)
  assert.match(source, /开始测试会发起真实上游请求/)
  assert.doesNotMatch(source, /费用|账单|消费|退款|净额|价[格钱]|USD/)
  assert.doesNotMatch(source, /测试用户账号|测试用户密码|oneClickModelValidation/)
  assert.match(source, /persist\(current\)[\s\S]*api\.startOperatorModelTest\(/)
  assert.match(source, /current\.id \? await props\.state\.api\.operatorModelTest\(current\.id, signal\) : await props\.state\.api\.operatorModelTestAttempt\(current\.key, signal\)/)
  assert.equal(source.match(/api\.startOperatorModelTest\(/g).length, 1)
  assert.match(source, /class="test-stage" role="status"[\s\S]*<progress v-if="isRunning \|\| test\?\.status === 'succeeded'" :value="test\?\.status === 'succeeded' \? 1 : undefined"/)
  assert.match(source, /v-if="test\.message && \(test\.status === 'failed' \|\| test\.status === 'submit_unknown'\)"/)
  assert.match(source, /statusLabels\[test\.status\]/)
  assert.match(source, /class="test-mode"[\s\S]*:href="state\.api\.operatorModelTestImageFixtureUrl\(\)"/)
  assert.match(source, /<pre>\{\{ test\.text \}\}<\/pre>/)
  assert.match(source, /URL\.createObjectURL\(blob\)/)
  assert.match(source, /URL\.revokeObjectURL\(mediaUrl\.value\)/)
  assert.match(source, /<video v-if="mediaUrl && mediaType === 'video'" :src="mediaUrl" controls/)
})

test('picture modal selects a supported mode, submits once, and restores the attempt using GET', async () => {
  const url = new URL('../src/modules/model-diagnostics/OperatorModelTestModal.vue', import.meta.url)
  const { descriptor } = parse(readFileSync(url, 'utf8'))
  const script = compileScript(descriptor, { id: 'operator-picture-test' }).content
  const js = ts.transpileModule(script, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const linked = js.replace(/from ['"](vue|\.\.?\/[^'"]+)['"]/g, (_, name) =>
    `from ${JSON.stringify(name === 'vue' ? import.meta.resolve(name) : name.endsWith('/ModelIcon.vue') ? 'data:text/javascript,export default {}' : new URL(`${name}.ts`, url).href)}`)
  const { default: component } = await import(`data:text/javascript,${encodeURIComponent(linked)}`)
  const renderer = createRenderer({ createComment: () => ({}), insert: () => {}, remove: () => {} })
  const modelId = 'catalog/image'
  const result = { ...receipt, model_id: modelId, mode: 'text_to_image', media_ready: false }
  const requests = [], storage = new Map()
  const state = { mockMode: false, profile: { id: 'operator' }, explain: error => error.message, api: {
    async operatorModelTestOptions(model) { requests.push(['options', model]); return { modes: ['text', 'text_to_image'] } },
    async startOperatorModelTest(model, mode, key) {
      requests.push(['submit', model, mode, key]); assert.match([...storage.values()][0], new RegExp(key)); return result
    },
    async operatorModelTest(id) { requests.push(['status', id]); return result },
  } }
  const prior = globalThis.window
  globalThis.window = { sessionStorage: {
    getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key),
  } }
  const mount = () => {
    const app = renderer.createApp({ ...component, render: () => null }, { state, modelId, blocker: '', preferredMode: 'image_to_image' })
    return [app, app.mount({}).$.setupState]
  }
  let app, modal
  try {
    ;[app, modal] = mount()
    await new Promise(setImmediate)
    assert.deepEqual(modal.modes, ['text_to_image'])
    assert.equal(modal.mode, 'text_to_image')
    await Promise.all([modal.startTest(), modal.startTest()])
    assert.equal(modal.test.status, 'succeeded')
    app.unmount()
    ;[app, modal] = mount()
    await new Promise(setImmediate)
    assert.equal(modal.test.id, result.id)
    assert.deepEqual(requests.map(item => item[0]), ['options', 'submit', 'status', 'options'])
    assert.deepEqual(requests[1].slice(1, 3), [modelId, 'text_to_image'])
  } finally {
    app?.unmount()
    if (prior === undefined) delete globalThis.window
    else globalThis.window = prior
  }
})

test('mock text testing requires publication but image modes can test the catalog directly', async () => {
  const source = readFileSync(new URL('../src/api/mock.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const linked = js.replace(/from ['"]\.\/(client|types|mock-activation-export|mock-usage)(?:\.ts)?['"]/g, (_, name) => `from ${JSON.stringify(new URL(`../src/api/${name}.ts`, import.meta.url).href)}`)
  const { createMockApi } = await import(`data:text/javascript,${encodeURIComponent(linked)}`)
  const user = createMockApi('user')
  const api = createMockApi('admin')
  const model = 'demo-text'
  user.setToken('mock-user')
  await assert.rejects(user.operatorModelTestOptions(model), error => error.status === 401)
  api.setToken('mock-admin')
  assert.deepEqual(await api.operatorModelTestOptions(model), { modes: [] })
  const draft = (await api.upstreamOfferings()).items.find(offering => offering.public_model_id === model)
  await api.setUpstreamOfferingEnabled(draft.offering_id, true)
  assert.deepEqual(await api.operatorModelTestOptions(model), { modes: ['text'] })
  const wallet = await api.wallet()
  const generationCount = (await api.generations()).items.length
  const tested = await api.startOperatorModelTest(model, 'text', 'attempt')
  assert.equal(tested.status, 'succeeded')
  assert.match(tested.text, /未调用上游/)
  assert.deepEqual(await api.operatorModelTestAttempt('attempt'), tested)
  assert.deepEqual(await api.operatorModelTest(tested.id), tested)
  assert.deepEqual(await api.startOperatorModelTest(model, 'text', 'attempt'), tested)
  await assert.rejects(api.startOperatorModelTest(model, 'image_to_image', 'attempt'), error => error.status === 409)
  const imageModel = 'demo-image'
  assert.ok((await api.upstreamOfferings()).items.every(item => item.model_id !== imageModel || item.status === 'draft'))
  assert.deepEqual(await api.operatorModelTestOptions(imageModel), { modes: ['text_to_image', 'image_to_image'] })
  for (const [mode, hasReference] of [['text_to_image', false], ['image_to_image', true]]) {
    const receipt = await api.startOperatorModelTest(imageModel, mode, `${mode}-attempt`)
    assert.equal(receipt.model_id, imageModel)
    assert.equal(receipt.mode, mode)
    assert.equal(receipt.media_ready, true)
    assert.equal(receipt.input.image === true, hasReference)
    assert.deepEqual(await api.operatorModelTestAttempt(`${mode}-attempt`), receipt)
  }
  await assert.rejects(api.startOperatorModelTest('gpt-image-2', 'image_to_image', 'unsupported'), error => error.status === 422)
  assert.deepEqual(await api.wallet(), wallet)
  assert.equal((await api.generations()).items.length, generationCount)
})
