import assert from 'node:assert/strict'
import { test } from 'node:test'
import { mediaSummary } from '../src/modules/user-generations/media-summary.ts'

test('task summaries use recorded media settings only', () => {
  assert.equal(mediaSummary({ type: 'image', media_summary: { requested_image_size: '1536x1024', requested_image_count: 2 } }), '1536 × 1024 · 2 张')
  assert.equal(mediaSummary({ type: 'video', media_summary: { requested_resolution: '1080p', requested_aspect_ratio: '16:9', requested_seconds: 10 } }), '1080p · 16:9 · 10 秒')
  assert.equal(mediaSummary({ type: 'image' }), '—')
  assert.equal(mediaSummary({ type: 'text', media_summary: { requested_seconds: 10 } }), '—')
})
