import assert from 'node:assert/strict'
import { test } from 'node:test'
import { mediaParameterRows, requestMode, usageSummary } from '../src/modules/wallet/usage-presentation.ts'

test('wallet usage is specific to the recorded task type', () => {
  assert.equal(requestMode({ type: 'text', stream: false }), '非流式')
  assert.equal(requestMode({ type: 'text', stream: true }), '流式')
  assert.equal(usageSummary({ type: 'text', input_tokens: 12298, output_tokens: 13 }), '12,298 / 13 Token')
  assert.equal(usageSummary({ type: 'text', input_tokens: null, output_tokens: null }), '—')
  assert.equal(requestMode({ type: 'image_generation', request_mode: '同步' }), '同步')
  assert.equal(usageSummary({ type: 'image_generation', media_usage: { images: 1 } }), '—')
  assert.equal(usageSummary({ type: 'video_generation', media_usage: { billable_seconds: 4, resolution: '480p' } }), '4 秒 · 480p')
  assert.equal(usageSummary({ type: 'video_generation' }, '未记录'), '未记录')
  assert.equal(requestMode({ type: 'image_generation' }, '未记录'), '未记录')
})

test('saved media settings show only the available fields', () => {
  const image = { type: 'image_edit', media_parameters: { size: '1024x1536', aspect_ratio: '2:3' } }
  assert.equal(usageSummary(image), '1024 × 1536 · 2:3')
  assert.deepEqual(mediaParameterRows(image), [{ label: '尺寸', value: '1024 × 1536' }, { label: '比例', value: '2:3' }])
  assert.equal(usageSummary({ type: 'image', media_parameters: { resolution: '2k' } }), '2k')
  assert.equal(usageSummary({ type: 'video', media_parameters: { seconds: 5, resolution: '720p', aspect_ratio: '16:9' } }), '720p · 16:9 · 5 秒')
  assert.equal(usageSummary({ type: 'video', media_parameters: { size: '1280x720', seconds: 4 } }), '1280 × 720 · 4 秒')
  assert.equal(usageSummary({ type: 'text', input_tokens: 12, output_tokens: 3, media_parameters: { seconds: 5 } }), '12 / 3 Token')
  assert.deepEqual(mediaParameterRows({ type: 'video' }), [])
})
