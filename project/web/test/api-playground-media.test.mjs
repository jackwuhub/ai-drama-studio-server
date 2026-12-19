import assert from 'node:assert/strict'
import { test } from 'node:test'
import { gatewayRequest } from '../src/modules/api-playground/common.ts'
import { buildMediaRequest, mediaOptions, mediaTaskPath, parseMediaResult, readMediaBlob, videoDuration } from '../src/modules/api-playground/media.ts'

const id = '008b82a3-d89a-4fcd-98a0-f4b69aace44e'
const otherId = '108b82a3-d89a-4fcd-98a0-f4b69aace44e'
const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/6Fp7AAAAAElFTkSuQmCC'
const image = new File([Buffer.from(png, 'base64')], 'scene.png', { type: 'image/png' })
const makeModel = (capability, protocol, endpoint, media_inputs, parameters) => ({
  id: 'published-model', capability, api: [{ protocol, endpoint, async: !endpoint.startsWith('/v1beta/'), media_inputs }], parameters,
})
const images = makeModel('image_generation', 'openai_images', '/v1/images/generations', undefined, {
  size: '1024x1024', quality: 'high', n: 1, unlisted_extension: 'never-send',
})
const edit = makeModel('image_edit', 'openai_images', '/v1/images/edits', { image: 1 })
const videos = makeModel('video_generation', 'openai_videos', '/v1/videos', { images: 2, start_frame: 1, end_frame: 1, videos: 3, audios: 2 }, {
  count: { minimum: 5, maximum: 15, required: true }, resolution: '720p',
})

test('modes require exact public routes and explicitly declared image slots', () => {
  assert.deepEqual(mediaOptions({ ...videos, api: [] }), [])
  const audioOnly = makeModel('video_generation', 'openai_videos', '/v1/videos', { audios: 1 })
  assert.deepEqual(mediaOptions(audioOnly).map(mode => mode.mode), ['text_to_video'])
  const imaging = mediaOptions(videos)[1]
  assert.equal(imaging.mode, 'image_to_video')
  assert.deepEqual(imaging.imageFields, [{ field: 'images', maximum: 2 }, { field: 'start_frame', maximum: 1 }, { field: 'end_frame', maximum: 1 }])
  assert.deepEqual(mediaOptions({ ...edit, api: [{ ...edit.api[0], media_inputs: {} }] }), [])
  const gemini = makeModel('text', 'gemini_generate_content', '/v1beta/models/{id}:generateContent')
  assert.deepEqual(mediaOptions(gemini), [])
  assert.deepEqual(mediaOptions({ ...images, api: [{ ...images.api[0], endpoint: 'https://external.invalid/v1/images/generations' }] }), [])
})

test('image text generation sends supported JSON settings and local image edits send browser multipart', async () => {
  const json = await buildMediaRequest(images, mediaOptions(images)[0], { prompt: '  a lighthouse  ' })
  assert.equal(json.path, '/v1/images/generations')
  assert.deepEqual(JSON.parse(json.body), { model: images.id, prompt: 'a lighthouse', size: '1024x1024', quality: 'high', n: 1, response_format: 'url' })
  const form = await buildMediaRequest(edit, mediaOptions(edit)[0], { prompt: 'time lapse', files: { image: [image] } })
  assert.equal(form.path, '/v1/images/edits')
  assert.deepEqual(form.headers, {})
  assert.equal(form.body.get('image').name, 'scene.png')
  assert.equal(form.body.get('response_format'), 'url')
  await assert.rejects(buildMediaRequest(edit, mediaOptions(edit)[0], { prompt: 'text', files: { image: [image, image] } }), /数量上限/)
  await assert.rejects(buildMediaRequest(edit, mediaOptions(edit)[0], { prompt: 'text', files: { image: [new File([new Uint8Array(764 * 1024 + 1)], 'large.png', { type: 'image/png' })] } }), /764 KiB/)
})

test('video duration and multipart arrays follow public constraints', async () => {
  const [text, video] = mediaOptions(videos)
  assert.deepEqual(videoDuration(videos), { minimum: 5, maximum: 15, fixed: undefined, required: true })
  await assert.rejects(buildMediaRequest(videos, text, { prompt: 'camera moves forward' }), /正整数/)
  await assert.rejects(buildMediaRequest(videos, text, { prompt: 'crane', seconds: 4 }), /正整数/)
  const json = await buildMediaRequest(videos, text, { prompt: 'crane', seconds: 15 })
  assert.deepEqual(JSON.parse(json.body), { model: videos.id, prompt: 'crane', resolution: '720p', seconds: 15 })
  const form = await buildMediaRequest(videos, video, { prompt: 'pan', seconds: 5, files: { images: [image, image] } })
  assert.equal(form.path, '/v1/videos')
  assert.equal(form.body.get('seconds'), '5')
  assert.equal(form.body.getAll('images').length, 2)
  assert.equal(form.body.has('count'), false)
  await assert.rejects(buildMediaRequest(videos, video, { prompt: 'pan', seconds: 5, files: { images: [image], start_frame: [image] } }), /不能混传/)
  await assert.rejects(buildMediaRequest(videos, video, { prompt: 'pan', seconds: 5, files: { image: [image] } }), /数量上限/)
  await assert.rejects(buildMediaRequest(videos, video, { prompt: 'pan', seconds: 5, files: { images: [image, image, image] } }), /数量上限/)
  const fixed = { ...videos, parameters: { count: { minimum: 5, maximum: 5 } } }
  assert.equal(JSON.parse((await buildMediaRequest(fixed, text, { prompt: 'pan' })).body).seconds, 5)
  const perRequest = { ...videos, parameters: { count: { minimum: 5, maximum: 15 }, prompt: 'text' } }
  assert.equal(JSON.parse((await buildMediaRequest(perRequest, text, { prompt: 'pan', seconds: 10 })).body).seconds, 10)
  await assert.rejects(buildMediaRequest(perRequest, text, { prompt: 'pan', seconds: 4 }), /正整数/)
})

test('media options forward only published choices and preserve fixed settings', async () => {
  const pic = { ...images, parameters: { size: { values: ['1024x1024', '1536x1024'] }, quality: ['auto', 'high'], n: { minimum: 1, maximum: 1 } } }
  const picMode = mediaOptions(pic)[0]
  const picResult = JSON.parse((await buildMediaRequest(pic, picMode, { prompt: 'test', settings: { size: '1536x1024', quality: '' } })).body)
  assert.equal(picResult.size, '1536x1024')
  assert.equal(picResult.quality, undefined)
  assert.equal(picResult.n, 1)
  await assert.rejects(buildMediaRequest(pic, picMode, { prompt: 'test', settings: { size: '256x256' } }), /公开取值范围/)
  const movie = { ...videos, parameters: { count: 5, resolution: { values: ['480p', '720p'], required: true }, aspect_ratio: ['16:9', '9:16'] } }
  const movieMode = mediaOptions(movie)[1]
  await assert.rejects(buildMediaRequest(movie, movieMode, { prompt: 'test', files: { images: [image] } }), /请选择分辨率/)
  const form = await buildMediaRequest(movie, movieMode, { prompt: 'test', files: { images: [image] }, settings: { resolution: '720p', aspect_ratio: '9:16' } })
  assert.equal(form.body.get('resolution'), '720p')
  assert.equal(form.body.get('aspect_ratio'), '9:16')
  assert.equal(form.body.get('seconds'), '5')
})

test('Gemini image models use advertised native JSON sent with the frozen 1K 1:1 contract', async () => {
  const model = makeModel('image_edit', 'gemini_generate_content', '/v1beta/models/{id}:generateContent', { image: 1 })
  const option = mediaOptions(model)[0]
  const request = await buildMediaRequest(model, option, { prompt: 'edit scene', files: { image: [image] } })
  assert.equal(request.path, '/v1beta/models/published-model:generateContent')
  assert.deepEqual(JSON.parse(request.body), {
    contents: [{ role: 'user', parts: [{ text: 'edit scene' }, { inlineData: { mimeType: 'image/png', data: png } }] }],
    generationConfig: { responseModalities: ['TEXT', 'IMAGE'], imageConfig: { imageSize: '1K', aspectRatio: '1:1' } },
  })
  const result = await parseMediaResult(option, Response.json({ task_id: id, status: 'succeeded', candidates: [{ content: { parts: [{ inlineData: { mimeType: 'image/png', data: png } }] } }] }))
  assert.equal(result.inline.type, 'image/png')
})

test('status and downloads only use fixed platform task paths; external or mismatched links fail closed', async () => {
  const video = mediaOptions(videos)[0]
  const path = `/v1/videos/${id}`
  assert.equal(mediaTaskPath(video, id), path)
  assert.throws(() => mediaTaskPath(video, '../external'), /任务 ID 无效/)
  const pending = await parseMediaResult(video, Response.json({ task_id: id, status: 'submit_unknown', result_url: 'https://external.invalid' }))
  assert.deepEqual(pending, { id, status: 'submit_unknown' })
  for (const result_url of ['https://external.invalid/video', '//external.invalid/content', `${path}/content?key=abc`, `/v1/videos/${otherId}/content`]) {
    await assert.rejects(parseMediaResult(video, Response.json({ id, status: 'succeeded', result_url })), /未访问该地址/)
  }
  await assert.rejects(parseMediaResult(video, Response.json({ id: otherId, status: 'succeeded' }), id), /不匹配/)
  const complete = await parseMediaResult(video, Response.json({ id, status: 'succeeded', result_url: `${path}/content` }), id)
  assert.equal(complete.contentPath, `${path}/content`)
  const stillImage = mediaOptions(edit)[0]
  const imagePath = `/v1/images/generations/${id}/content`
  assert.equal((await parseMediaResult(stillImage, Response.json({ task_id: id, status: 'succeeded', data: [{ url: imagePath }] }))).contentPath, imagePath)
  await assert.rejects(readMediaBlob(stillImage, new Response('<script>', { headers: { 'content-type': 'text/html' } })), /媒体文件/)
  assert.equal((await readMediaBlob(video, new Response(new Blob(['bytes'], { type: 'video/mp4' })))).type, 'video/mp4')
})

test('mocked submit, status, and download each carry the platform Key only on pinned same-origin requests', async context => {
  const calls = []
  const option = mediaOptions(videos)[1]
  const statusPath = `/v1/videos/${id}`
  context.mock.method(globalThis, 'fetch', async (path, init) => {
    calls.push({ path, init })
    if (path === '/v1/videos') return Response.json({ id, status: 'queued' }, { status: 202 })
    if (path === statusPath) return Response.json({ id, status: 'succeeded', result_url: `${statusPath}/content` })
    if (path === `${statusPath}/content`) return new Response(new Blob(['media'], { type: 'video/mp4' }))
    assert.fail(`Unexpected fetch: ${path}`)
  })
  const key = 'mock-platform-key'
  const request = await buildMediaRequest(videos, option, { prompt: 'pan', seconds: 3, files: { images: [image] } })
  const queued = await parseMediaResult(option, await gatewayRequest(request.path, key, { method: 'POST', body: request.body, headers: { 'Idempotency-Key': 'mock-media-1' } }))
  const completed = await parseMediaResult(option, await gatewayRequest(mediaTaskPath(option, queued.id), key), queued.id)
  assert.equal((await readMediaBlob(option, await gatewayRequest(completed.contentPath, key))).type, 'video/mp4')
  await assert.rejects(gatewayRequest('https://external.invalid/v1/videos', key))
  assert.deepEqual(calls.map(({ path }) => path), ['/v1/videos', statusPath, `${statusPath}/content`])
  assert.equal(calls[0].init.headers.get('Idempotency-Key'), 'mock-media-1')
  assert.equal(calls[0].init.headers.has('Content-Type'), false)
  for (const { init } of calls) {
    assert.equal(init.headers.get('Authorization'), `Bearer ${key}`)
    assert.equal(init.mode, 'same-origin')
    assert.equal(init.redirect, 'error')
    assert.equal(init.credentials, 'omit')
  }
})
