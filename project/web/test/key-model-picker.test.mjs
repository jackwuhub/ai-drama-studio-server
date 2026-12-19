import assert from 'node:assert/strict'
import { test } from 'node:test'
import { keyModelFallback, keyModelSelection } from '../src/modules/api-keys/model-picker.ts'
import { modeSummary } from '../src/shared/model-catalog.ts'

const image = { offering_id: 'off-image', id: 'draw-v1', name: '示例图片', capability: 'image_generation' }
const editor = { offering_id: 'off-edit', id: 'edit-v1', capability: 'image_edit' }
const video = { offering_id: 'off-video', id: 'movie-v1', capability: 'video_generation', modes: ['text_to_video', 'image_to_video'] }
const catalog = [image, editor, video, { id: 'no-offering' }, { ...image, name: 'duplicate' }]

test('the picker partitions actual offerings and keeps the whitelist visible through filters', () => {
  const initial = keyModelSelection(catalog, [], 'all', '')
  assert.deepEqual(initial.available, [image, editor, video])
  const added = keyModelSelection(catalog, ['off-image', 'off-image', 'no-offering', 'disabled'], 'video', ' MOVIE ')
  assert.deepEqual(added.selected, [image])
  assert.deepEqual(added.available, [editor, video])
  assert.deepEqual(added.visible, [video])
  const removed = keyModelSelection(catalog, [], 'image', '示例图片')
  assert.deepEqual(removed.selected, [])
  assert.deepEqual(removed.visible, [image])
  assert.deepEqual(keyModelSelection(catalog, [], 'image', '').visible, [image, editor])
})

test('model capabilities use declared modes or a conservative capability fallback', () => {
  assert.equal(modeSummary(video.modes, keyModelFallback(video)), '文生视频、图生视频')
  assert.equal(modeSummary(editor.modes, keyModelFallback(editor)), '图生图')
  assert.equal(modeSummary([], keyModelFallback({})), '能力未标注')
})
