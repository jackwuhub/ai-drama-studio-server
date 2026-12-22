import assert from 'node:assert/strict'
import test from 'node:test'
import { currentModelPriceEstimate, displayPriceRate, listingPriceSummary, newModelPriceEstimate } from '../src/modules/model-diagnostics/pricing.ts'
import { formatPriceEstimate } from '../src/shared/business-number.ts'

test('catalog preview uses one comparable group and updates with markup before saving', () => {
  const selection = { price: { catalog_price: {} }, catalogModel: { billing_unit: 'token', upstream_spec: {}, channel_prices: [
    { group: 'missing-output', usd_rates: { per_1000_uncached_input: '0.1' } },
    { group: 'b', usd_rates: { per_1000_uncached_input: '2', per_1000_output: '6' } },
    { group: 'a', usd_rates: { per_1000_uncached_input: '1', per_1000_output: '4', per_1000_cache_read: '0' } },
  ] } }
  assert.deepEqual(newModelPriceEstimate(selection, '25'), [
    { field: 'per_1000_uncached_input', upstream: 1, estimated: 1.25 },
    { field: 'per_1000_output', upstream: 4, estimated: 5 },
    { field: 'per_1000_cache_read', upstream: 0, estimated: 0 },
  ])
  assert.equal(newModelPriceEstimate(selection, '50')[0].estimated, 1.5)
  assert.deepEqual(newModelPriceEstimate(selection, ''), [])
})

test('declared fixed rate previews, while unknown or unverified rates are not invented', () => {
  assert.deepEqual(newModelPriceEstimate({ price: { operator_declared: { billing_unit: 'second', upstream_usd: '2' } } }, '10'), [
    { field: 'per_second', upstream: 2, estimated: 2.2 },
  ])
  assert.deepEqual(newModelPriceEstimate({ price: { operator_declared: {} } }, '10'), [])
  assert.deepEqual(newModelPriceEstimate({ price: { catalog_price: { ledger_only: true } } }, '10'), [])
})

test('editing shows the saved-markup preview immediately and updates without fetching catalog pricing', () => {
  const config = { supports_markup_edit: true, markup_percent: '25', price_preview: {
    points_per_yuan: '1', upstream_rates: { unit: 'request', per_request: '2' },
  } }
  assert.deepEqual(currentModelPriceEstimate(config, '25'), [{ field: 'per_request', upstream: 2, estimated: 2.5 }])
  assert.deepEqual(currentModelPriceEstimate(config, '50'), [{ field: 'per_request', upstream: 2, estimated: 3 }])
  const dynamic = { ...config, price_preview: { points_per_yuan: '1', tiered_sample: { points: '4' } } }
  assert.deepEqual(currentModelPriceEstimate(dynamic, '25'), [{ field: 'tiered_sample', upstream: 4, estimated: 5 }])
  assert.deepEqual(currentModelPriceEstimate(dynamic, ''), [])
  assert.deepEqual(currentModelPriceEstimate({ ...dynamic, price_preview: undefined }, '25'), [])
})

test('table shows the saved dynamic price estimate without an upstream catalog refresh', () => {
  const model = { current_configuration_revision: 1, pricing_rule: { unit: 'tiered' }, aicost_billing: { markup_percent: '25' },
    price_preview: { points_per_yuan: '1', tiered_sample: { points: '4' } } }
  assert.deepEqual(listingPriceSummary(model), { markup: '25', rates: [{ label: '/百万 Token 示例', upstream: 4, marked: 5, pinned: true }] })
  assert.deepEqual(listingPriceSummary({ ...model, price_preview: undefined }), { markup: '25', rates: [] })
})

test('listing displays all pinned token dimensions per million, including legacy saved points', () => {
  const upstream_rates = { unit: 'token', per_1000_uncached_input: '0.00032', per_1000_output: '0.0016',
    per_1000_cache_read: '0.000016', per_1000_cache_write: '0.0004' }
  const offering = { current_configuration_revision: 1, pricing_rule: upstream_rates,
    aicost_billing: { markup_percent: '10', points_per_usd: '1' }, price_preview: { points_per_yuan: '1', upstream_rates } }
  const display = rates => rates.map(({ label, upstream, marked }) => [label, formatPriceEstimate(upstream), formatPriceEstimate(marked)])
  assert.deepEqual(display(listingPriceSummary(offering).rates), [
    ['未缓存输入 / 百万 Token', '0.32', '0.352'], ['输出 / 百万 Token', '1.6', '1.76'],
    ['缓存读取 / 百万 Token', '0.016', '0.0176'], ['缓存写入 / 百万 Token', '0.4', '0.44'],
  ])
  const legacyBilling = { markup_percent: '25', points_per_usd: '2' }
  assert.deepEqual(display(listingPriceSummary({ ...offering, aicost_billing: legacyBilling }).rates)[2],
    ['缓存读取 / 百万 Token', '0.016', '0.016'])
  assert.deepEqual(display(listingPriceSummary({ ...offering, aicost_billing: legacyBilling, price_preview: undefined }).rates), [
    ['未缓存输入 / 百万 Token', '0.128', '0.32'], ['输出 / 百万 Token', '0.64', '1.6'],
  ])
  assert.deepEqual(display(listingPriceSummary({ ...offering, current_configuration_revision: undefined, price_preview: undefined }, {
    billing_unit: 'token', channel_prices: [{ group: 'main', usd_rates: upstream_rates }],
  }).rates), [['未缓存输入 / 百万 Token', '0.32', '0.352'], ['输出 / 百万 Token', '1.6', '1.76']])
})

test('display conversion preserves exact decimal rates and leaves non-token units alone', () => {
  assert.equal(displayPriceRate('per_1000_cache_read', '0.000000000012345678901'), '0.000000012345678901')
  assert.equal(displayPriceRate('per_1000_cache_write', '0'), '0')
  assert.equal(displayPriceRate('per_1000_output', undefined), undefined)
  assert.equal(displayPriceRate('per_image', '0.000016'), '0.000016')
  assert.equal(displayPriceRate('tiered_sample', 1.5), 1.5)
})

test('legacy factors explain saved prices but never multiply new AICost estimates', () => {
  const offering = { current_configuration_revision: 1, pricing_rule: { unit: 'second', per_second: '18' },
    aicost_billing: { markup_percent: '25', points_per_usd: '7.2' } }
  const price_preview = { points_per_yuan: '1', upstream_rates: { unit: 'second', per_second: '2' } }
  const config = { supports_markup_edit: true, markup_percent: '25', pricing_rule: offering.pricing_rule }
  assert.deepEqual(currentModelPriceEstimate({ ...config, price_preview }, '50', offering), [{ field: 'per_second', upstream: 2, estimated: 3 }])
  const [fallback] = currentModelPriceEstimate(config, '50', offering)
  assert.ok(Math.abs(fallback.estimated - 3) < 1e-12)
  assert.equal(fallback.current, '18')
  assert.deepEqual(listingPriceSummary({ ...offering, price_preview }).rates, [{ label: '/秒', upstream: 2, marked: 18, pinned: true }])
  assert.deepEqual(listingPriceSummary({ ...offering, current_configuration_revision: undefined }, { billing_unit: 'second',
    channel_prices: [{ group: 'g', usd_rates: { per_second: '2' } }] }).rates, [{ label: '/秒', upstream: 2, marked: 2.5 }])
})
