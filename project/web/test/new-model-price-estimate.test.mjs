import assert from 'node:assert/strict'
import test from 'node:test'
import { currentModelPriceEstimate, displayPriceRate, listingPriceSummary, newModelPriceEstimate, textListingPrice } from '../src/modules/model-diagnostics/pricing.ts'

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

test('catalog fixed rates can be previewed, while missing rates are not invented', () => {
  assert.deepEqual(newModelPriceEstimate({ catalogModel: { billing_unit: 'second', upstream_spec: {}, channel_prices: [{ group: 'g', usd_rates: { per_second: '2' } }] } }, '10'), [
    { field: 'per_second', upstream: 2, estimated: 2.2 },
  ])
  assert.deepEqual(newModelPriceEstimate({}, '10'), [])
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

test('table leaves tiered prices to usage settlement rather than treating the editing sample as a tariff', () => {
  const model = { current_configuration_revision: 1, pricing_rule: { unit: 'tiered' }, aicost_billing: { markup_percent: '25' },
    price_preview: { points_per_yuan: '1', tiered_sample: { points: '4' } } }
  assert.deepEqual(listingPriceSummary(model), { unitLabel: '', rates: [], note: '按实际用量结算' })
})

test('actual bill mode suppresses the pinned numeric tariff even when markup is editable', () => {
  const pricing_rule = { unit: 'request', per_request: '3.48' }
  const offering = { pricing_rule, aicost_billing: { markup_percent: '20', points_per_usd: '1' } }
  const config = { supports_markup_edit: true, markup_percent: '20', pricing_rule }
  assert.equal(currentModelPriceEstimate(config, '20', offering).length, 1)
  assert.deepEqual(currentModelPriceEstimate({ ...config, pricing_actual_only: true }, '20', offering), [])
  assert.deepEqual(currentModelPriceEstimate(config, '20', { ...offering, pricing_actual_only: true }), [])
})

test('listing displays the saved token tariff per million, independent of preview and legacy markup', () => {
  const pricing_rule = { unit: 'token', per_1000_uncached_input: '0.000352', per_1000_output: '0.001760',
    per_1000_cache_read: '0', per_1000_cache_write: 'unknown' }
  const offering = { current_configuration_revision: 1, pricing_rule,
    aicost_billing: { markup_percent: '10', points_per_usd: '7.2' }, price_preview: { points_per_yuan: '1', upstream_rates: { unit: 'token', per_1000_uncached_input: '200' } } }
  const { unitLabel, rates } = listingPriceSummary(offering)
  assert.equal(unitLabel, '积分 / 百万 Token')
  assert.deepEqual(rates, [
    { label: '未缓存输入', points: '0.352' }, { label: '输出', points: '1.76' }, { label: '缓存读取', points: '0' },
  ])
})

test('display conversion preserves exact decimal rates and leaves non-token units alone', () => {
  assert.equal(displayPriceRate('per_1000_cache_read', '0.000000000012345678901'), '0.000000012345678901')
  assert.equal(displayPriceRate('per_1000_cache_write', '0'), '0')
  assert.equal(displayPriceRate('per_1000_output', undefined), undefined)
  assert.equal(displayPriceRate('per_image', '0.000016'), '0.000016')
  assert.equal(displayPriceRate('tiered_sample', 1.5), 1.5)
})

test('compact token price pairs saved input or output with a verifiable conversion only', () => {
  const offering = { pricing_rule: { unit: 'token', per_1000_uncached_input: '0.018', per_1000_output: '0.009', per_1000_cache_read: '0' },
    aicost_billing: { markup_percent: '25', points_per_usd: '7.2' }, price_preview: { tiered_sample: { points: '5' } } }
  assert.deepEqual(textListingPrice(offering), { downstream: '9', upstream: 1, markup: '25' })
  assert.deepEqual(textListingPrice({ ...offering, aicost_billing: { markup_percent: '25' } }), { downstream: '9', upstream: undefined, markup: '25' })
  assert.equal(textListingPrice({ ...offering, pricing_actual_only: true }), undefined)
  assert.equal(textListingPrice({ ...offering, ledger_only: true }), undefined)
  assert.equal(textListingPrice({ ...offering, pricing_rule: { unit: 'tiered' } }), undefined)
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
  assert.deepEqual(listingPriceSummary({ ...offering, price_preview }).rates, [{ label: '参考价', points: '18' }])
  assert.deepEqual(listingPriceSummary({ ...offering, api: [{ mode: 'video_upscale' }] }).rates, [])
})
