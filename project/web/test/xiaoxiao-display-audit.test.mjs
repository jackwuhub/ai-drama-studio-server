import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { listingPriceSummary } from '../src/modules/model-diagnostics/pricing.ts'

test('catalog replay renders a reference price for every followed draft', {
  skip: !process.env.XIAOXIAO_AUDIT_EXPORT && 'set XIAOXIAO_AUDIT_EXPORT to the Go audit export',
}, () => {
  const rows = JSON.parse(readFileSync(process.env.XIAOXIAO_AUDIT_EXPORT, 'utf8'))
  assert.ok(rows.length > 0)
  const missing = rows.filter(row => {
    const price = listingPriceSummary(row)
    return !price.rates.length || !price.unitLabel
  }).map(row => row.id)
  assert.deepEqual(missing, [])
})
