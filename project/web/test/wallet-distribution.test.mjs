import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { ApiClient } from '../src/api/client.ts'

test('wallet distribution uses server totals, not current history rows', async () => {
  const usage = { text: '0.123456', image: '21.000001', video: '5' }
  const api = new ApiClient('user', async () => Response.json({ items: [], available_points: '4.000001', reserved_points: '2.500001', usage_by_type: usage }))
  api.setToken('test-session')
  const page = await api.consumption('', 'video')
  assert.deepEqual(page.usage_by_type, usage)
  assert.equal(page.reserved_points, '2.500001')
  const view = readFileSync(new URL('../src/modules/wallet/index.vue', import.meta.url), 'utf8')
  assert.match(view, /const usage = page\?\.usage_by_type/)
  assert.match(view, /key: 'remaining', label: '剩余', points: usage \? page\?\.available_points : undefined/)
  assert.match(view, /key: 'reserved', label: '预占', points: usage \? page\?\.reserved_points/)
  for (const key of Object.keys(usage)) assert.ok(view.includes(`points: usage?.${key}`))
  assert.doesNotMatch(view, /title="(?:可用积分|预占积分)"/)
})

test('wallet model filter shows shared icons without replacing searchable labels', () => {
  const view = readFileSync(new URL('../src/modules/wallet/index.vue', import.meta.url), 'utf8')
  assert.match(view, /:options="modelOptions" show-search option-filter-prop="label" allow-clear/)
  assert.match(view, /<template #option="\{ model, label \}">\s*<span[^>]*><ModelIcon :model-id="model" size="small" \/><span>\{\{ label \}\}/)
  assert.match(view, /<template #optionLabel="option">\s*<span[^>]*><ModelIcon :model-id="option\.model" size="small" \/><span>\{\{ option\.label \}\}/)
})
