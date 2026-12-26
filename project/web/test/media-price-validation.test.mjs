import assert from 'node:assert/strict'
import { test } from 'node:test'
import { hasPositiveMediaPrice } from '../src/modules/model-diagnostics/media-price-validation.ts'

test('zero media base is valid with positive additions', () => {
  const rule = { unit:'second', per_second:'0', additive_prices:{ dimensions:[
    { field:'resolution', unit:'second', rates:{ '720p':'0.1', '1080p':'0.2' } },
  ] } }
  assert.equal(hasPositiveMediaPrice(rule), true)
  rule.additive_prices.dimensions[0].rates = { '720p':'0', '1080p':'0.000000' }
  assert.equal(hasPositiveMediaPrice(rule), false)
  assert.equal(hasPositiveMediaPrice({ unit:'second', per_second:'0' }), false)
  assert.equal(hasPositiveMediaPrice({ unit:'request', per_request:'1' }), true)
})
