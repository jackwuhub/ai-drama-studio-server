import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'

async function loadMock(env) {
  const source = readFileSync(new URL('../src/api/mock.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const linked = js.replace(/from ['"](\.\.?\/[^'"]+\.ts)['"]/g, (_, name) => `from ${JSON.stringify(new URL(name, new URL('../src/api/mock.ts', import.meta.url)).href)}`)
  return (await import(`data:text/javascript,${encodeURIComponent(`import.meta.env = ${JSON.stringify(env)};\n${linked}`)}`)).createMockApi
}

const fixtureEnv = { VITE_API_MODE: 'mock', VITE_BROWSER_FLOW: '1' }

test('browser fixtures require both flags and are absent from the operator mock', async () => {
  for (const env of [{}, { VITE_API_MODE: 'mock' }, { VITE_BROWSER_FLOW: '1' }, { ...fixtureEnv, VITE_API_MODE: 'real' }]) {
    const createMockApi = await loadMock(env)
    const api = createMockApi('user')
    assert.equal(api.hasSession(), false)
    assert.deepEqual((await api.publicModels()).items, [])
    assert.equal((await api.consumption()).total_consumed_points, '12.500000')
  }
  const createMockApi = await loadMock(fixtureEnv)
  assert.deepEqual((await createMockApi('admin').publicModels()).items, [])
  const api = createMockApi('user')
  assert.equal(api.hasSession(), false)
  assert.deepEqual((await api.publicModels()).items.map(model => model.capability), ['text', 'image_edit', 'video_generation'])
  await assert.rejects(api.createQuote({ model_id: 'browser-fixture-image-edit', parameters: {} }), { status: 401 })
  api.setToken('fixture-user')
  assert.equal(createMockApi('user').hasSession(), false)
})

test('Key whitelist mock persists offering changes without changing the Key or its history', async () => {
  const api = (await loadMock(fixtureEnv))('user')
  const demoId = 'key-demo-001'
  await assert.rejects(api.keyModels(demoId), { status: 401 })
  api.setToken('fixture-user')
  await assert.rejects(api.keyModels('missing-key'), { status: 404 })
  const { items: [text, image] } = await api.models()
  const { allowed_offering_ids: [legacyId] } = await api.keyModels(demoId)
  assert.notEqual(legacyId, text.offering_id)
  await assert.rejects(api.updateKeyModels(demoId), { status: 422 })
  await assert.rejects(api.updateKeyModels(demoId, [text.id]), { status: 422 })
  await api.updateKeyModels(demoId, [legacyId, text.offering_id])
  assert.equal((await api.keys()).items.find(key => key.key_id === demoId).allowed_models_count, 2)
  await assert.rejects(api.updateKeyModels(demoId, [text.offering_id], undefined, '0.0000001'), { status: 422, code: 'INVALID_INPUT' })
  await assert.rejects(api.updateKeyModels(demoId, [text.offering_id], undefined, '12.499999'), { status: 422, code: 'KEY_LIMIT_BELOW_USAGE' })
  assert.deepEqual((await api.keyModels(demoId)).allowed_offering_ids, [legacyId, text.offering_id])
  await api.updateKeyModels(demoId, [text.offering_id])
  await assert.rejects(api.updateKeyModels(demoId, [legacyId, text.offering_id]), { status: 422 })

  const created = await api.createKey('whitelist test', [text.offering_id])
  const [usage, jobs] = await Promise.all([api.keyUsage(created.key_id), api.keyJobs(created.key_id)])
  await api.keyStatus(created.key_id, 'pause')
  await api.updateKeyModels(created.key_id, [image.offering_id], undefined, '20.125')
  const summary = async () => (await api.keys()).items.find(key => key.key_id === created.key_id)
  assert.equal((await summary()).points_limit, '20.125000')
  await api.updateKeyModels(created.key_id, [image.offering_id])
  assert.equal((await summary()).points_limit, '20.125000')
  await api.updateKeyModels(created.key_id, undefined, undefined, '')
  assert.equal((await summary()).points_limit, null)
  const whitelist = await api.keyModels(created.key_id)
  assert.deepEqual(whitelist, { allowed_offering_ids: [image.offering_id], model_access_mode: 'allowlist' })
  assert.equal((await summary()).model_access_mode, 'allowlist')
  assert.deepEqual(await api.keySecret(created.key_id), { secret: created.secret })
  assert.deepEqual(await api.keyUsage(created.key_id), usage)
  assert.deepEqual(await api.keyJobs(created.key_id), jobs)
  await api.deleteKey(created.key_id)
  assert.deepEqual(await api.keyModels(created.key_id), whitelist)
  await assert.rejects(api.updateKeyModels(created.key_id, [text.offering_id]), { status: 409, code: 'KEY_INACTIVE' })
  assert.deepEqual(await api.keyModels(created.key_id), whitelist)
})

test('mock defaults to all models and clearing an explicit allowlist restores all models', async () => {
  const api = (await loadMock(fixtureEnv))('user')
  api.setToken('fixture-user')
  const { items: [text] } = await api.models()
  const created = await api.createKey('default all')
  const id = created.key_id
  const allModels = { allowed_offering_ids: [], model_access_mode: 'all' }
  assert.equal(created.model_access_mode, 'all')
  assert.deepEqual(await api.keyModels(id), allModels)
  await api.updateKeyModels(id, [text.offering_id])
  assert.deepEqual(await api.keyModels(id), { allowed_offering_ids: [text.offering_id], model_access_mode: 'allowlist' })
  await api.updateKeyModels(id, [])
  assert.deepEqual(await api.keyModels(id), allModels)
  assert.equal((await api.keys()).items.find(key => key.key_id === id).model_access_mode, 'all')
})

test('browser fixtures produce settled jobs, same-origin downloads, and accumulating mock consumption', async t => {
  const requests = []
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    requests.push({ path, options })
    const name = path.split('/').at(-1)
    assert.ok(name === 'image.png' || name === 'video.mp4')
    const folder = name === 'image.png' ? 'httpapi/fixtures' : 'modeltestfixture'
    const bytes = readFileSync(new URL(`../../internal/${folder}/${name}`, import.meta.url))
    return new Response(bytes, { headers: { 'Content-Type': name === 'image.png' ? 'image/png' : 'video/mp4' } })
  })
  const api = (await loadMock(fixtureEnv))('user')
  api.setToken('fixture-user')
  const [text, image, video] = (await api.publicModels()).items
  assert.equal((await api.wallet()).available_points, '100.000000')

  const textInput = { model_id: text.id, capability: text.capability, body: { stream: true, messages: [{ role: 'user', content: 'test' }] } }
  const readText = async () => new Response(await api.streamTextGeneration(textInput, 'text-key')).text()
  const sse = await readText()
  assert.match(sse, /这是模拟文字生成结果，未调用上游。/)
  const textResult = JSON.parse(sse.match(/event: result\ndata: (.+)/)[1])
  assert.equal(textResult.status, 'succeeded')
  assert.equal((await api.generation(textResult.job_id)).download_available, false)
  assert.equal(await readText(), sse)

  const imageQuote = await api.createQuote({ model_id: image.id, parameters: {} })
  assert.equal(imageQuote.quoted_points, '1.000000')
  const media = { model_id: image.id, capability: image.capability, quote_id: imageQuote.id }
  await assert.rejects(api.submitMediaGeneration({ ...media, body: { prompt: 'edit' } }, 'image-key'), { status: 422 })
  const imageInput = { ...media, body: { prompt: 'edit', image: 'iVBORw0KGgo=' } }
  const imageJob = await api.submitMediaGeneration(imageInput, 'image-key')
  assert.deepEqual(await api.submitMediaGeneration(imageInput, 'image-key'), imageJob)
  await assert.rejects(api.submitMediaGeneration(imageInput, 'new-image-key'), { status: 422 })
  assert.equal((await api.generation(imageJob.job_id)).actual_charged_points, imageQuote.quoted_points)

  assert.equal((await api.quoteParameters(video.id)).video_reference_image, true)
  const withVideo = async (count, image) => {
    const quote = await api.createQuote({ model_id: video.id, parameters: { count } })
    const job = await api.submitMediaGeneration({ model_id: video.id, capability: video.capability, quote_id: quote.id, body: { prompt: 'animate', count, ...(image ? { image } : {}) } }, `video-${count}`)
    return { ...job, quote }
  }
  const videoPlain = await withVideo(2)
  const videoRef = await withVideo(3, 'iVBORw0KGgo=')
  assert.equal(videoPlain.quote.quoted_points, '1.000000')
  assert.equal(videoRef.quote.quoted_points, '1.500000')
  assert.equal((await api.generations('video')).items.length, 2)
  const videoTasks = await api.generations('video', '', 'in_progress', false, 1, undefined, { includeSummary: true })
  assert.deepEqual(videoTasks.items, [])
  assert.deepEqual(videoTasks.summary, { all: 2, in_progress: 0, download_available: 2, unfinished: 0 })

  await assert.rejects(api.generationVideo(imageJob.job_id), { status: 404 })
  const png = await api.generationImage(imageJob.job_id)
  const mp4 = await api.generationVideo(videoRef.job_id)
  assert.equal(png.type, 'image/png')
  assert.equal(mp4.type, 'video/mp4')
  assert.equal(Buffer.from(await png.arrayBuffer()).toString('hex', 0, 8), '89504e470d0a1a0a')
  assert.equal(Buffer.from(await mp4.arrayBuffer()).toString('ascii', 4, 8), 'ftyp')
  assert.deepEqual(requests, ['image.png', 'video.mp4'].map(name => ({
    path: `/model-test-fixtures/${name}`, options: { method: 'GET', mode: 'same-origin', credentials: 'omit', redirect: 'error' },
  })))

  const consumption = await api.consumption()
  assert.deepEqual(consumption.items.map(item => item.job_id), [videoRef.job_id, videoPlain.job_id, imageJob.job_id, textResult.job_id])
  assert.equal(consumption.total_consumed_points, '3.750000')
  assert.equal((await api.wallet()).available_points, '96.250000')
  assert.deepEqual((await api.consumption('', 'text')).items.map(item => item.job_id), [textResult.job_id])
})
