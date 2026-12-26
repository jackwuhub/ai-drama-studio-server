import assert from 'node:assert/strict'
import { test } from 'node:test'
import { platformPriceDetails } from '../src/modules/model-diagnostics/capability-price-details.ts'

test('saved token prices use the million token display basis', () => {
  const rows = platformPriceDetails({ pricing_rule: { unit: 'token', per_1000_uncached_input: '0.001', per_1000_output: '0.005' } })
  assert.deepEqual(rows, [
    { label: '计费单位', value: '积分 / 百万 Token' },
    { label: '未缓存输入 / 百万 Token', value: '1 积分' },
    { label: '输出 / 百万 Token', value: '5 积分' },
  ])
})

test('media combinations and additional prices retain their units', () => {
  assert.deepEqual(platformPriceDetails({ pricing_rule: { unit: 'second',
    media_prices: { fields: ['resolution'], rows: [{ values: { resolution: '720p' }, rate: '0.5' }] } } }), [
    { label: '计费单位', value: '积分 / 秒' }, { label: '分辨率 720p', value: '0.5 积分 / 秒' },
  ])
  assert.deepEqual(platformPriceDetails({}), [])
})
