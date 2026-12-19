import assert from 'node:assert/strict'
import { test } from 'node:test'
import { groupLoadedReferrals } from '../src/utils/referral-groups.ts'

function binding(upstream_user_id, upstream_account, downstream_user_id, downstream_account, bound_at = '2026-12-15T01:00:00Z') {
  return { upstream_user_id, upstream_account, downstream_user_id, downstream_account, bound_at }
}

test('merges the same upstream across loaded keyset pages without losing binding order', () => {
  const first = [binding('parent-a', 'alice', 'child-1', 'one'), binding('parent-b', 'bob', 'child-2', 'two')]
  const second = [binding('parent-a', 'alice', 'child-3', 'three', '2026-12-15T02:00:00Z')]
  assert.deepEqual(groupLoadedReferrals([...first, ...second]), [
    { upstream_user_id: 'parent-a', upstream_account: 'alice', downstream: [
      { downstream_user_id: 'child-1', downstream_account: 'one', bound_at: '2026-12-15T01:00:00Z' },
      { downstream_user_id: 'child-3', downstream_account: 'three', bound_at: '2026-12-15T02:00:00Z' },
    ] },
    { upstream_user_id: 'parent-b', upstream_account: 'bob', downstream: [
      { downstream_user_id: 'child-2', downstream_account: 'two', bound_at: '2026-12-15T01:00:00Z' },
    ] },
  ])
  assert.equal(first.length, 2, 'grouping must not mutate loaded pages')
})

test('separates identical usernames with different upstream UUIDs and does not recurse through descendants', () => {
  const groups = groupLoadedReferrals([
    binding('parent-a', 'same', 'child', 'child-account'),
    binding('parent-b', 'same', 'other-child', 'other'),
    binding('child', 'child-account', 'grandchild', 'grandchild-account'),
  ])
  assert.deepEqual(groups.map(group => [group.upstream_user_id, group.downstream.map(row => row.downstream_user_id)]), [
    ['parent-a', ['child']], ['parent-b', ['other-child']], ['child', ['grandchild']],
  ])
  assert.equal(groups[0].downstream.some(row => row.downstream_user_id === 'grandchild'), false)
})

test('empty results, singleton and repeated binding boundaries remain stable', () => {
  assert.deepEqual(groupLoadedReferrals([]), [])
  const one = binding('parent', '<script>alert(1)</script>', 'child', 'account')
  assert.deepEqual(groupLoadedReferrals([one, one]), [{ upstream_user_id: 'parent', upstream_account: one.upstream_account, downstream: [
    { downstream_user_id: 'child', downstream_account: 'account', bound_at: one.bound_at },
  ] }])
})
