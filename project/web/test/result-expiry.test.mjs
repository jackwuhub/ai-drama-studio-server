import test from 'node:test'
import assert from 'node:assert/strict'
import { remainingDownloadSeconds } from '../src/modules/user-generations/result-expiry.ts'

test('download countdown uses the server deadline without extending it', () => {
  const expires = '2026-12-27T10:00:00Z'
  const end = Date.parse(expires)
  assert.equal(remainingDownloadSeconds(expires, end - 3600000), 3600)
  assert.equal(remainingDownloadSeconds(expires, end - 1), 1)
  assert.equal(remainingDownloadSeconds(expires, end), 0)
  assert.equal(remainingDownloadSeconds(expires, end + 5000), 0)
  assert.equal(remainingDownloadSeconds(undefined, end), undefined)
  assert.equal(remainingDownloadSeconds('not-a-date', end), undefined)
})
