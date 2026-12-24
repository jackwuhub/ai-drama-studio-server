import assert from 'node:assert/strict'
import { test } from 'node:test'
import { requestMode, usageSummary } from '../src/modules/wallet/usage-presentation.ts'

test('wallet usage is specific to the recorded task type', () => {
  assert.equal(requestMode({ type: 'text', stream: false }), '非流式')
  assert.equal(requestMode({ type: 'text', stream: true }), '流式')
  assert.equal(usageSummary({ type: 'text', input_tokens: 12298, output_tokens: 13 }), '12,298 / 13 Token')
  assert.equal(usageSummary({ type: 'text', input_tokens: null, output_tokens: null }), '—')
  assert.equal(requestMode({ type: 'image_generation', request_mode: '同步' }), '同步')
  assert.equal(usageSummary({ type: 'image_generation', media_usage: { images: 1 } }), '1 张')
  assert.equal(usageSummary({ type: 'video_generation', media_usage: { billable_seconds: 4, resolution: '480p' } }), '4 秒 · 480p')
  assert.equal(usageSummary({ type: 'video_generation' }, '未记录'), '未记录')
  assert.equal(requestMode({ type: 'image_generation' }, '未记录'), '未记录')
})
