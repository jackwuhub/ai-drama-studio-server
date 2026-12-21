import assert from 'node:assert/strict'
import { test } from 'node:test'
import { canonicalPoints, formatPoints } from '../src/shared/points.ts'
import { formatBusinessNumber, formatBusinessPercent, formatPriceEstimate } from '../src/shared/business-number.ts'
import { decimal } from '../src/modules/admin-overview/presentation.ts'

test('points and RMB displays remove trailing zeros without rounding significant digits', () => {
  for (const [raw, expected] of [['0.000000', '0'], ['-0.000000', '0'], ['12.340000', '12.34'], ['-12.300000', '-12.3'], ['0.00000100', '0.000001'], ['90', '90'], [null, '—']]) {
    assert.equal(formatPoints(raw), expected)
    assert.equal(decimal(raw), expected)
  }
  assert.equal(decimal('9876543210123456.10000000000100'), '987654321012.35万')
})

test('business numbers use decimal rounding without changing exact input values', () => {
  for (const [raw, expected] of [['0.012345', '0.012345'], ['-0.010005', '-0.010005'], ['1.234567e-7', '0.0000001234567'], ['99.999999999', '99.999999999'], ['100.005', '100.01'], ['-100.005', '-100.01'], ['9999.994', '9999.99'], ['9999.995', '1万'], ['-10050', '-1.01万'], [1234567n, '123.46万'], [Infinity, '—'], ['invalid', '—']]) {
    assert.equal(formatBusinessNumber(raw), expected)
  }
  assert.equal(canonicalPoints('10050.123400'), '10050.1234')
})

test('percentages round to at most two decimal places without padding or abbreviating', () => {
  for (const [raw, label] of [[99.76076555023924, '99.76%'], ['7.100', '7.1%'], ['7.00', '7%'], ['0.005', '0.01%'], ['-0.0049', '0%'], ['-99.995', '-100%'], [12400, '12400%'], [null, '—']]) {
    assert.equal(formatBusinessPercent(raw), label)
  }
})

test('computed price previews round noisy decimals without hiding tiny nonzero rates', () => {
  assert.equal(formatPriceEstimate(0.00008999999999999999), '0.00009')
  assert.equal(formatPriceEstimate(0.00008999999999999999 * 1.1), '0.000099')
  assert.equal(formatPriceEstimate(0.1234567890125), '0.123456789013')
  assert.equal(formatPriceEstimate(1.23e-13), '1.23e-13')
  assert.equal(formatPriceEstimate(100.125), '100.13')
  assert.equal(formatPriceEstimate(undefined), '—')
  assert.equal(formatBusinessNumber('0.1234567890125'), '0.1234567890125')
})
