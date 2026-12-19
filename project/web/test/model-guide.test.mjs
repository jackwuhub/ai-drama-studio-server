import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { guideCategories, guideGateway, guideModel } from '../src/modules/public-models/guide-examples.ts'

const module = name => readFileSync(new URL(`../src/modules/public-models/${name}.vue`, import.meta.url), 'utf8')

test('guide is available both in the catalog and in model detail, without invoking a live API', () => {
  const view = module('index')
  const guide = module('ModelGuide')
  assert.match(view, /<ModelGuide\s*\/>/)
  assert.match(view, /<ModelGuide[^>]+:model="selectedModel" :public-id="publicId\(selectedModel\)"/)
  assert.deepEqual(guideCategories.map(category => category.label), ['文字', '图片', '视频'])
  assert.ok(guideCategories.every(category => category.request && category.options))
  assert.match(guide, /GET \/v1\/models/)
  assert.match(guide, /<a-modal[^>]+title="API 使用文档"/)
  assert.match(guide, /<section v-else-if="detail"[^>]*>\s*<h3>支持的功能与字段/)
  assert.doesNotMatch(view, /<h3>API Key 调用|<h3>调用规格/)
  assert.doesNotMatch(guide, /fetch\(|localStorage|sessionStorage|clipboard|curl|<input|sk-[a-zA-Z0-9]/)
})

test('guide uses configured gateway or current origin, and marks Baidu as non-callable', () => {
  assert.deepEqual(guideGateway(undefined, 'http://127.0.0.1:5173'), { root: 'http://127.0.0.1:5173', placeholder: false })
  assert.deepEqual(guideGateway('https://api.example.test/', 'http://127.0.0.1:5173'), { root: 'https://api.example.test', placeholder: false })
  for (const url of [undefined, 'https://www.baidu.com', 'https://www.baidu.com.', 'https://api.example.test/v1']) {
    assert.deepEqual(guideGateway(url, undefined), { root: 'https://www.baidu.com', placeholder: true })
  }
  const guide = module('ModelGuide')
  assert.match(guide, /gateway\.placeholder[^>]*role="note"[^>]*>[\s\S]*?百度域名仅为占位，不能调用。.*切勿向占位地址发送真实 Key/)
  assert.match(guide, /VITE_MODEL_GATEWAY_URL[^\n]*VITE_API_MODE === 'mock'[^\n]*window\.location\.origin/)
  assert.doesNotMatch(guide, /href|writeText/)
})

const show = (capability, api, parameters = {}) => guideModel({ capability, api, parameters }, value => value)
const route = (protocol, endpoint, details = {}) => ({ protocol, endpoint, mode: 'native', streaming: false, async: false, ...details })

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
  assert.deepEqual(minimal.parameters, [])
  assert.deepEqual(show('video_generation', undefined).routes, [])
})
