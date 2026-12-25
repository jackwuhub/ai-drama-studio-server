import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { showPendingCharge } from '../src/modules/generations/status.ts'

test('settled targets are never presented as pending charges', () => {
  for (const settlement_status of ['settled', 'charged', 'failed', 'not_applicable', 'awaiting_bill']) {
    assert.equal(showPendingCharge({ settlement_status, due_points: '0.010097' }), false)
  }
  assert.equal(showPendingCharge({ settlement_status: 'pending', due_points: '0.010097' }), true)
  assert.equal(showPendingCharge({ settlement_status: 'pending', due_points: null }), false)
  assert.equal(showPendingCharge({ due_points: '0.010097' }), false)
})

test('both task detail views use the pending charge predicate', () => {
  for (const module of ['user-generations', 'admin-generations']) {
    const view = readFileSync(new URL(`../src/modules/${module}/index.vue`, import.meta.url), 'utf8')
    assert.match(view, /v-if="showPendingCharge\(/)
  }
})
