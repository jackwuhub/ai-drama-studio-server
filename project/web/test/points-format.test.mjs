import assert from 'node:assert/strict'
import { test } from 'node:test'
import { formatPoints } from '../src/shared/points.ts'
import { decimal } from '../src/modules/admin-overview/presentation.ts'

test('points and RMB displays remove trailing zeros without rounding significant digits', () => {
  for (const [raw, expected] of [['0.000000', '0'], ['-0.000000', '0'], ['12.340000', '12.34'], ['-12.300000', '-12.3'], ['0.00000100', '0.000001'], ['90', '90'], [null, '—']]) {
    assert.equal(formatPoints(raw), expected)
    assert.equal(decimal(raw), expected)
  }
  assert.equal(decimal('9876543210123456.10000000000100'), '9,876,543,210,123,456.100000000001')
})
