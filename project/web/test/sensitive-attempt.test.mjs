import assert from 'node:assert/strict'
import { test } from 'node:test'
import { SensitiveAttempt } from '../src/shared/sensitive-attempt.ts'

test('unknown result preserves key and rejects altered payload', () => {
  const attempt = new SensitiveAttempt()
  const key = attempt.keyFor({ user: 'a', amount: '1.000001' })
  assert.equal(attempt.keyFor({ user: 'a', amount: '1.000001' }), key)
  assert.throws(() => attempt.keyFor({ user: 'a', amount: '2.000001' }), /上一次操作结果尚未确认/)
  attempt.clear()
  assert.notEqual(attempt.keyFor({ user: 'a', amount: '2.000001' }), key)
})
