import assert from 'node:assert/strict'
import { test } from 'node:test'
import { hasImageBatch, imagePricePerRequest, isImageBatchField } from '../src/modules/model-diagnostics/image-price-unit.ts'

test('single image prices convert to the same request price', () => {
  const rule = { unit: 'image', per_image: '0.039', additive_prices: { dimensions: [
    { field: 'size', unit: 'image', rates: { '1024x1024': '0.01' } },
  ] } }
  assert.deepEqual(imagePricePerRequest(rule, false), { unit: 'request', per_request: '0.039',
    additive_prices: { dimensions: [{ field: 'size', unit: 'request', rates: { '1024x1024': '0.01' } }] } })
  assert.deepEqual(imagePricePerRequest(rule, true), rule)
  assert.equal(rule.unit, 'image')
})

test('legacy multi-image fields retain their pricing basis', () => {
  assert.equal(isImageBatchField({ name: 'count', maximum: 1 }), false)
  assert.equal(isImageBatchField({ name: 'count', allowed_values: [1, 4] }), true)
  assert.equal(hasImageBatch({ capabilities: [{ id: 'image_generation', parameters: [{ name: 'count', maximum: 4 }] }] }), true)
})
