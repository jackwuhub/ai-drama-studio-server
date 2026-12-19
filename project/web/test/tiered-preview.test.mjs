import assert from 'node:assert/strict'
import { test } from 'node:test'
import { buildTieredPreview } from '../src/modules/model-diagnostics/tiered-preview.ts'

// Representative expressions from the 2026-12-17 snapshot. Keep the fixtures
// here so this test also runs without the operator's local catalog export.
const sol = '(len <= 272000 ? tier("base", p * 2 + c * 10 + cr * 0.1 + cc * 2.5) : tier("long_context", p * 4 + c * 15 + cr * 0.2 + cc * 5)) * (param("service_tier") == "priority" ? 2 : 1) * (param("service_tier") == "ultrafast" ? 6 : 1) * (param("service_tier") == "fast" ? 2 : 1)'
const terra = '(len < 200000 ? tier("subscription", p * 1 + c * 5 + cr * 0.05 + cc * 1.25) : tier("subscription", p * 2 + c * 7.5 + cr * 0.1 + cc * 2.5)) * (param("service_tier") == "priority" ? 2 : 1) * (param("service_tier") == "ultrafast" ? 6 : 1) * (param("service_tier") == "priority" ? 2 : 1)'
const sol6 = '(len < 272000 ? tier("base", p * 2 + c * 10 + cr * 0.2 + cc * 2.5) : tier("long_context", p * 4 + c * 15 + cr * 0.4 + cc * 5)) * (param("service_tier") == "\u200bpriority" ? 2 : 1)'
const luna = '(len < 200000 ? tier("base", p * 1 + c * 6 + cr * 0.1 + cc * 4.5) : tier("第2档", p * 2 + c * 12 + cr * 0.2 + cc * 9)) * (param("service_tier") == "priority" ? 2 : 1) * (param("service_tier") == "fast" ? 2 : 1)'
const groups = [
  { name: 'gpt-plus号池', ratio: 0.08 },
  { name: 'gpt-pro号池', ratio: 0.15 },
  { name: 'gpt-pro大客户号池', ratio: 0.25 },
]

function approximately(actual, expected) {
  assert.ok(Math.abs(actual - expected) < 1e-12, `expected ${actual} ≈ ${expected}`)
}

test('default 100万 example scales the parsed rates and reference amounts for each exact group', () => {
  const preview = buildTieredPreview(sol, groups)
  assert.ok(preview)
  assert.equal(preview.comparison, '<=')
  assert.equal(preview.threshold, 272_000)
  assert.equal(preview.referenceTokens, 1_000_000)
  assert.equal(preview.serviceMultiplier, 1)
  assert.deepEqual(preview.example, {
    branch: 'lower', length: 80_000, inputTokens: 80_000, outputTokens: 20_000,
    cacheReadTokens: 0, cacheWriteTokens: 0, repetitions: 10, totalTokens: 1_000_000,
  })
  assert.deepEqual(preview.rows.map(({ group, ratio }) => ({ name: group, ratio })), groups)
  const row = preview.rows[0]
  assert.equal(row.lower.label, 'base')
  assert.deepEqual(row.lower, { label: 'base', input: 0.16, output: 0.8, cacheRead: 0.008, cacheWrite: 0.2 })
  assert.equal(row.upper.label, 'long_context')
  approximately(row.example.perRequest, 0.0288)
  preview.rows.forEach(({ example }, index) => approximately(example.total, [0.288, 0.54, 0.9][index]))
})

test('upper example uses actual long requests and keeps the same total and token mix', () => {
  const preview = buildTieredPreview(sol, groups, 'ultrafast', 'upper')
  assert.ok(preview)
  assert.equal(preview.serviceMultiplier, 6)
  assert.deepEqual(preview.example, {
    branch: 'upper', length: 400_000, inputTokens: 400_000, outputTokens: 100_000,
    cacheReadTokens: 0, cacheWriteTokens: 0, repetitions: 2, totalTokens: 1_000_000,
  })
  approximately(preview.rows[0].example.perRequest, 1.488)
  approximately(preview.rows[0].example.total, 2.976)
  assert.equal(buildTieredPreview(luna, groups).rows[0].upper.label, '第2档')
})

test('selecting an exact service multiplies repeated predicates and never trims invisible characters', () => {
  const priority = buildTieredPreview(terra, groups, 'priority')
  assert.deepEqual(priority.serviceTiers, [{ value: 'priority', multiplier: 4 }, { value: 'ultrafast', multiplier: 6 }])
  assert.equal(priority.serviceMultiplier, 4)
  assert.equal(priority.rows[0].lower.label, 'subscription')
  assert.equal(priority.rows[0].upper.label, 'subscription')
  assert.equal(buildTieredPreview(terra, groups, 'ultrafast').serviceMultiplier, 6)
  assert.equal(buildTieredPreview(sol6, groups, 'priority').serviceMultiplier, 1)
  assert.equal(buildTieredPreview(sol6, groups, '\u200bpriority').serviceMultiplier, 2)
  assert.deepEqual(buildTieredPreview(sol6, groups).serviceTiers, [{ value: '\u200bpriority', multiplier: 2 }])
})

test('the same sample length can choose different branches at the comparator boundary', () => {
  const inclusive = buildTieredPreview(sol.replace('272000', '80000'), groups)
  const exclusive = buildTieredPreview(sol.replace('<= 272000', '< 80000'), groups)
  assert.equal(inclusive.example.length, 80_000)
  assert.equal(exclusive.example.length, 40_000)
  assert.equal(exclusive.example.totalTokens, 1_000_000)
})

test('unsupported syntax is rejected in full instead of displaying a partially parsed estimate', () => {
  const unsupported = [
    `${sol} trailing`, `${sol}; throw 0`, `${sol} * 2`, `${sol} /* comment */`,
    sol.replace('len <= 272000', 'len >= 272000'), sol.replace('272000', '1e6'),
    sol.replace('p * 2', 'p * 2 ** 2'), sol.replace('0.1', '-0.1'),
    sol.replace(' + cc * 2.5', ''), sol.replace('cc * 2.5', 'cc1h * 2.5'),
    sol.replace('"base"', '`base`'), sol.replace('"base"', '"<script>"'),
    sol.replace('"service_tier"', '"unknown_param"'), sol.replace('"priority"', '"unknown_service"'),
    sol.replace('"priority"', '"\\u200bpriority"'), sol.replace('==', '==='),
    sol.replace('? 2 : 1', '? 2 : 2'), sol.replace('? 2 : 1', '? 0 : 1'),
    ' '.repeat(2049),
  ]
  for (const expression of unsupported) assert.equal(buildTieredPreview(expression, groups), null, expression)
  for (const ratio of [0, -1, NaN, Infinity, Number.MAX_VALUE]) {
    assert.equal(buildTieredPreview(sol, [{ name: 'bad', ratio }]), null)
  }
  assert.equal(buildTieredPreview(sol, []), null)
  assert.equal(buildTieredPreview(sol, [groups[0], groups[0]]), null)
})
