import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { guideBaseURL, guideConnection, guideModel, PUBLIC_GATEWAY } from '../src/modules/public-models/guide-examples.ts'

const module = name => readFileSync(new URL(`../src/modules/public-models/${name}.vue`, import.meta.url), 'utf8')

test('guide is only in model detail and copying never invokes the API', () => {
  const view = module('index')
  const guide = module('ModelGuide')
  assert.doesNotMatch(view, /<ModelGuide\s*\/>/)
  assert.match(view, /<ModelGuide[^>]+:model="selectedModel" :public-id="publicId\(selectedModel\)"/)
  assert.doesNotMatch(guide, /<a-modal/)
  assert.match(guide, /<section[^>]*>\s*<h3>API 使用文档/)
  assert.match(guide, /navigator\.clipboard\.writeText\(value\)/)
  assert.match(guide, /Base URL（接口基础地址）[\s\S]*完整请求地址[\s\S]*支持字段[\s\S]*JSON 请求示例/)
  assert.match(guide, /v-if="routes.length > 1"/)
  assert.doesNotMatch(view, /<h3>API Key 调用|<h3>调用规格/)
  assert.doesNotMatch(guide, /fetch\(|localStorage|sessionStorage|<input|sk-[a-zA-Z0-9]/)
})

test('guide separates protocol-specific Base URLs from the complete public HTTPS request address', () => {
  const [chat] = show('text', [route('openai_chat', '/v1/chat/completions')]).routes
  const example = guideConnection(chat, 'published-model', PUBLIC_GATEWAY)
  assert.equal(example.url, 'https://api.yuchuangworks.com/v1/chat/completions')
  const guide = module('ModelGuide')
  for (const protocol of ['openai_chat', 'openai_responses', 'openai_images', 'openai_videos']) {
    assert.equal(guideBaseURL(protocol, PUBLIC_GATEWAY), `${PUBLIC_GATEWAY}/v1`)
  }
  for (const protocol of ['anthropic_messages', 'gemini_generate_content']) {
    assert.equal(guideBaseURL(protocol, PUBLIC_GATEWAY), PUBLIC_GATEWAY)
  }
  assert.match(guide, /guideBaseURL\(route\.protocol, PUBLIC_GATEWAY\)/)
  assert.match(guide, /copy\('Base URL', selected\.baseURL\)/)
  assert.match(guide, /只通过证书校验通过的 HTTPS 连接发送 API Key/)
  assert.match(guide, /已授权该模型的<strong>平台 API Key/)
  assert.match(guide, /guideConnection\([^\n]*PUBLIC_GATEWAY\)/)
  assert.doesNotMatch(guide, /产品官网|cURL|window\.location|127\.0\.0\.1|localhost/)
})

test('request JSON uses the selected protocol body and no embedded credential', () => {
  const root = 'https://api.example.test'
  const text = show('text', [route('openai_chat', '/v1/chat/completions', { streaming: true }), route('anthropic_messages', '/v1/messages'), route('gemini_generate_content', '/v1beta/models/{id}:generateContent')])
  const [chat, claude, gemini] = text.routes.map(route => guideConnection(route, 'published-model', root))
  assert.equal(JSON.parse(chat.json).model, 'published-model')
  assert.equal(JSON.parse(chat.json).stream, true)
  assert.equal(JSON.parse(claude.json).max_tokens, 128)
  assert.equal(gemini.url, root + '/v1beta/models/published-model:generateContent')
  assert.equal(JSON.parse(gemini.json).contents[0].role, 'user')
  assert.doesNotMatch(gemini.json, /"model"|API_KEY/)
})

test('guide token limits are formatted only in prose; the copied request stays exact', () => {
  const [chat] = guideModel({ capability: 'text', max_output_tokens: 123456,
    parameters: { max_output_tokens: { maximum: 123456, default: 87654 } },
    api: [route('openai_chat', '/v1/chat/completions')] }, value => value).routes
  assert.match(chat.fields.find(field => field.key === 'max_tokens').condition, /上限 12\.35万.*默认值 8\.77万/)
  assert.equal(JSON.parse(guideConnection(chat, 'published-model', PUBLIC_GATEWAY).json).max_tokens, 87654)
})

test('text temperature follows each native protocol and keeps decimal values', () => {
  const routes = guideModel({ capability: 'text', api: [
    { ...route('openai_chat', '/v1/chat/completions'), temperature: { minimum: 0.2, maximum: 0.8, required: true } },
    { ...route('gemini_generate_content', '/v1beta/models/{id}:generateContent'), temperature: { maximum: 1, default: 0.7 } },
  ] }, value => value).routes
  assert.equal(JSON.parse(guideConnection(routes[0], 'model', PUBLIC_GATEWAY).json).temperature, 0.2)
  const gemini = JSON.parse(guideConnection(routes[1], 'model', PUBLIC_GATEWAY).json)
  assert.equal(gemini.generationConfig.temperature, 0.7)
  assert.equal(gemini.temperature, undefined)
})

test('video reference mode and legacy Gemini square size use their wire fields', () => {
  const video = show('video_generation', [route('openai_videos', '/v1/videos', { async: true })],
    { seconds: { minimum: 4, maximum: 45 }, reference_mode: { values: ['reference'], required: true } }).routes[0]
  assert.equal(JSON.parse(guideConnection(video, 'model', PUBLIC_GATEWAY).json).reference_mode, 'reference')
  const image = show('image_generation', [route('gemini_generate_content', '/v1beta/models/{id}:generateContent', { mode: 'adapted' })],
    { resolution: '1024x1024' }).routes[0]
  assert.equal(JSON.parse(guideConnection(image, 'model', PUBLIC_GATEWAY).json).generationConfig.imageConfig.imageSize, '1K')
})

test('media requests match valid paired settings and upload required local files', () => {
  const root = 'https://api.example.test'
  const video = guideModel({ capability: 'video_generation', parameters: { count: { minimum: 5, maximum: 15 }, resolution: { values: ['720p', '1080p'] } },
    parameter_pairs: [{ fields: ['count', 'resolution'], pairs: [['10', '1080p']] }], api: [route('openai_videos', '/v1/videos', { async: true,
      video_uploads: { videos: { name: 'videos', max_count: 1, max_bytes: 4096, mime_types: ['video/mp4'], required: true } } })] }, value => value)
  const example = guideConnection(video.routes[0], 'published-model', root)
  assert.equal(JSON.parse(example.json).seconds, 10)
  assert.equal(JSON.parse(example.json).resolution, '1080p')
  assert.deepEqual(example.requiredFiles.map(file => file.field), ['videos'])
  assert.match(module('ModelGuide'), /multipart\/form-data[\s\S]*不是直接发送 JSON/)
})

const show = (capability, api, parameters = {}) => guideModel({ capability, api, parameters }, value => value)

test('image guide and JSON follow the published image settings', () => {
  const [image] = show('image_generation', [route('openai_images', '/v1/images/generations')],
    { size: { values: ['1024x1024', '1536x1024'] }, aspect_ratio: { values: ['1:1', '3:2'] } }).routes
  assert.deepEqual(image.fields.map(field => field.key), ['prompt', 'size', 'aspect_ratio'])
  const example = JSON.parse(guideConnection(image, 'achernar-seedream-5.0-pro', PUBLIC_GATEWAY).json)
  assert.equal(example.size, '1024x1024')
  assert.equal(example.aspect_ratio, '1:1')
  assert.equal(Object.hasOwn(example, 'quality'), false)
})
const route = (protocol, endpoint, details = {}) => ({ protocol, endpoint, mode: 'native', streaming: false, async: false, ...details })

test('one configured image offering documents both routes with the saved upload limit', () => {
  const upload = { name: 'image', required: true, max_count: 1, max_bytes: 8 << 20, mime_types: ['image/webp'] }
  const { routes } = show('image_generation', [route('openai_images', '/v1/images/generations'),
    route('openai_images', '/v1/images/edits', { media_inputs: { image: 1 }, image_upload: upload })])
  assert.equal(routes.length, 2)
  assert.deepEqual(routes[0].files, [])
  assert.deepEqual(routes[1].files, [{ field: 'image', filename: 'input.webp', required: true }])
})

test('text instructions respect the published protocols and streaming flags', () => {
  const result = show('text', [
    route('anthropic_messages', '/v1/messages'),
    route('gemini_generate_content', '/v1beta/models/{id}:streamGenerateContent?alt=sse', { streaming: true }),
    route('openai_chat', 'https://untrusted.test/v1/chat/completions'),
  ], { stream: true, internal_cost: 5 })
  assert.equal(result.category.label, '文字')
  assert.equal(result.routes.length, 2)
  assert.match(result.routes[0].auth, /x-api-key；anthropic-version: 2023-06-01/)
  assert.match(result.routes[0].body, /model、messages 和 max_tokens/)
  assert.equal(result.routes[0].streaming, false)
  assert.match(result.routes[1].body, /公开模型 ID.*contents/)
  assert.equal(result.routes[1].streaming, true)
  assert.deepEqual(result.parameters.map(item => item.key), ['stream'])
})

test('image instructions distinguish multipart edits and Gemini image input', () => {
  const result = show('image_edit', [route('openai_images', '/v1/images/edits', { async: true, media_inputs: { image: 1 } })],
    { size: ['1024x1024'], n: { minimum: 1, maximum: 1 } })
  assert.equal(result.category.label, '图片')
  assert.match(result.routes[0].body, /multipart\/form-data.*image 原图文件/)
  assert.equal(result.routes[0].async, true)
  assert.equal(result.routes[0].media, 'image（最多 1 个）')
  assert.deepEqual(result.parameters.map(item => item.value), ['1024x1024', '1'])
  const gemini = show('image_edit', [route('gemini_generate_content', '/v1beta/models/{id}:generateContent')])
  assert.match(gemini.routes[0].body, /inlineData.*generationConfig/)
})

test('video instructions show only published media and duration; unpublished APIs stay blank', () => {
  const published = route('openai_videos', '/v1/videos', { async: true, media_inputs: { images: 2, bad: 5, videos: 0 } })
  const video = show('video_generation', [published], { count: { minimum: 3, maximum: 6 } })
  assert.equal(video.category.label, '视频')
  assert.match(video.routes[0].body, /填写 seconds/)
  assert.equal(video.routes[0].media, 'images（最多 2 个）')
  assert.equal(video.parameters[0].value, '3–6')
  assert.match(video.routes[0].fields.find(field => field.key === 'seconds').condition, /3–6.*二选一/)
  assert.match(video.routes[0].fields.find(field => field.key === 'images').purpose, /数组/)
  assert.equal(video.routes[0].fields.some(field => field.key === 'videos' || field.key === 'bad'), false)
  const minimal = show('video_generation', [route('openai_videos', '/v1/videos')])
  assert.doesNotMatch(minimal.routes[0].body, /seconds|画幅|参考素材/)
  assert.deepEqual(minimal.routes[0].fields.map(item => item.key), ['model', 'prompt'])
  assert.deepEqual(minimal.parameters, [])
  assert.deepEqual(show('video_generation', undefined).routes, [])
})

test('upscale instructions advertise only local video, fixed resolution and FPS', () => {
  const video = show('video_generation', [route('openai_videos', '/v1/videos', { async: true, mode: 'video_upscale', media_inputs: { videos: 1 } })],
    { resolution: '1080p', fps: { values: [30, 60, 120, 240], default: 30 } })
  assert.match(video.routes[0].body, /multipart\/form-data.*先传 model.*不接受远程 URL.*后付/)
  assert.deepEqual(video.routes[0].fields.map(field => field.key), ['model', 'videos', 'resolution', 'fps'])
  assert.match(video.routes[0].fields[1].purpose, /80 MB.*MP4 或 MOV/)
  assert.match(video.routes[0].fields[2].purpose, /固定分辨率 1080p/)
  assert.equal(video.parameters.find(item => item.key === 'fps').defaultValue, '30')
  const required = show('video_generation', [route('openai_videos', '/v1/videos', { async: true, mode: 'video_upscale', media_inputs: { videos: 1 } })],
    { resolution: '1080p', fps: { values: [60, 120], required: true } })
  assert.match(required.routes[0].fields.find(item => item.key === 'fps').purpose, /^必填/)
})

const field = (route, key) => route.fields.find(field => field.key === key)
const slot = (name, mime_types, max_count, max_bytes, required = false) => ({ name, mime_types, max_count, max_bytes, required })

test('video guide copies the enabled audio toggle as an actual boolean', () => {
  const api = [route('openai_videos', '/v1/videos')]
  for (const [spec, expected] of [[{type:'boolean', default:false}, false], [{type:'boolean', required:true}, true], [{type:'boolean'}, undefined], ['audio-reference', undefined]]) {
    const { routes: [video] } = show('video_generation', api, { audio:spec })
    assert.equal(JSON.parse(guideConnection(video, 'video-fixture', PUBLIC_GATEWAY).json).audio, expected)
  }
})

test('guide shows configured Gemini options and OpenAI reference image arrays', () => {
  const [{ routes: [native] }, { routes: [edit] }] = [
    show('image_generation', [route('gemini_generate_content', '/v1beta/models/{id}:generateContent', { mode:'adapted' })],
      { size:{ values:['2K'], default:'2K' }, aspect_ratio:{ values:['16:9'], default:'16:9' } }),
    show('image_edit', [route('openai_images', '/v1/images/edits', { image_upload:slot('image', ['image/png'], 3, 100_000, true) })]),
  ]
  const example = guideConnection(native, 'gemini-fixture', PUBLIC_GATEWAY)
  assert.deepEqual(JSON.parse(example.json).generationConfig.imageConfig, { imageSize:'2K', aspectRatio:'16:9' })
  assert.ok(edit.fields.some(field => field.key === 'image[]'))
  assert.equal(guideConnection(edit, 'openai-fixture', PUBLIC_GATEWAY).requiredFiles[0].field, 'image[]')
})

test('published text routes ignore legacy image options but keep token defaults', () => {
  const text = guideModel({ capability: 'text', max_output_tokens: 256,
    parameters: { max_output_tokens: { maximum: 256, default: 128 }, stream: true }, api: [
      route('openai_chat', '/v1/chat/completions', { streaming: true, text_image_input: slot('images', ['image/webp'], 2, 128 * 1024, true) }),
      route('openai_responses', '/v1/responses', { text_image_input: slot('images', ['image/png'], 1, 512 * 1024) }),
      route('anthropic_messages', '/v1/messages', { text_image_input: slot('images', ['image/png'], 1, 1024) }),
      route('gemini_generate_content', '/v1beta/models/{id}:streamGenerateContent?alt=sse', { streaming: true }),
    ] }, value => value)
  const [chat, responses, claude, gemini] = text.routes
  assert.equal(text.parameters.find(row => row.key === 'max_output_tokens').defaultValue, '128')
  assert.match(field(chat, 'messages').example, /"role":"user"/)
  assert.equal(field(responses, 'input').purpose, '传入文字提示。')
  assert.match(field(responses, 'max_output_tokens').condition, /上限 256.*省略时使用默认值 128/)
  assert.match(field(chat, 'max_tokens').condition, /max_completion_tokens.*不能同时/)
  assert.match(field(claude, 'max_tokens').condition, /必填.*默认值 128/)
  assert.doesNotMatch(field(claude, 'max_tokens').condition, /省略/)
  assert.equal(field(gemini, 'generationConfig.maxOutputTokens').example, '128')
  assert.ok(field(chat, 'stream'))
  for (const other of [responses, claude, gemini]) assert.equal(field(other, 'stream'), undefined)
  for (const other of [chat, responses, claude, gemini]) assert.doesNotMatch(JSON.stringify(other), /image_url|inlineData|图片/)
})

test('published image edit uses the same restrictions on distinct wire formats', () => {
  const image_upload = slot('image', ['image/jpeg'], 1, 80 * 1024, true)
  const result = show('image_edit', [route('openai_images', '/v1/images/edits', { image_upload }),
    route('gemini_generate_content', '/v1beta/models/{id}:generateContent', { image_upload })],
  { quality: { values: ['high'], required: true }, size: ['1024x1024'], internal_cost: 'secret' })
  const [edit, gemini] = result.routes
  assert.equal(field(edit, 'image').example, 'input.jpg')
  assert.match(field(edit, 'image').condition, /必填.*1 张.*80 KiB.*image\/jpeg/)
  assert.equal(field(edit, 'quality').example, '"high"')
  assert.match(field(gemini, 'contents[].parts[].inlineData').example, /"mimeType":"image\/jpeg"/)
  assert.match(gemini.body, /responseModalities.*imageSize.*1K.*aspectRatio.*1:1/)
  assert.equal(field(gemini, 'size'), undefined, 'Gemini image size uses nested wire fields, not OpenAI size')
  assert.doesNotMatch(JSON.stringify(result), /internal_cost|secret/)
  assert.doesNotMatch(field(show('image_edit', [route('openai_images', '/v1/images/edits')]).routes[0], 'image').condition, /KiB|MiB|image\//)
})

test('published video local slots and allowed pairs override the count-only legacy guide', () => {
  const api = [route('openai_videos', '/v1/videos', { async: true, media_inputs: { reference_images: 3, audio_reference: 1, image: 1 }, video_uploads: {
    reference_images: slot('reference_images', ['image/jpeg'], 100, 2 * 1024 * 1024, true),
    audio_reference: slot('audio_reference', ['audio/mpeg'], 12, 1024),
    start_frame: slot('start_frame', ['image/png'], 2, 1024),
  } })]
  const model = { capability: 'video_generation', parameters: { count: { minimum: 5, maximum: 8, required: true }, resolution: ['720p', '1080p'], fps: { values: [30], gateway_only: true }, internal_cost: 'secret' },
    parameter_pairs: [{ fields: ['count', 'resolution'], pairs: [['5', '720p'], [8, '1080p'], ['4', '1080p'], [7, 'https://example.invalid']] },
      { fields: ['fps', 'resolution'], pairs: [['30', '720p']] }], api }
  const [video] = guideModel(model, value => value.includes('https://') ? '' : value).routes
  assert.match(video.body, /multipart\/form-data.*本地素材.*不接受 URL 或内联 Base64.*24 MiB/)
  assert.doesNotMatch(video.body, /不传素材时可用 JSON/)
  assert.match(field(video, 'reference_images').condition, /必填.*100 个文件.*2 MiB.*image\/jpeg.*重复同名/)
  assert.match(field(video, 'audio_reference').condition, /可选.*12 个文件.*1 KiB.*audio\/mpeg.*重复同名/)
  assert.doesNotMatch(field(video, 'audio_reference').condition, /同时传 reference_images/)
  assert.equal(field(video, 'start_frame'), undefined, 'single frame cannot declare multiples')
  assert.equal(field(video, 'image'), undefined)
  assert.deepEqual(video.pairs, [{ fields: ['seconds', 'resolution'], pairs: [['5', '720p'], ['8', '1080p']] }])
  assert.doesNotMatch(JSON.stringify(video), /"count"|"fps"|secret|example.invalid/)
  assert.match(module('ModelGuide'), /允许的参数组合.*pair\.fields/)
})
