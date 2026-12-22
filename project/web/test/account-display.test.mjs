import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parse } from 'vue/compiler-sfc'

function view(module) {
  const filename = `../src/modules/${module}/index.vue`
  const source = readFileSync(new URL(filename, import.meta.url), 'utf8')
  return parse(source, { filename }).descriptor.template.content
}

test('account and operator user views show usernames, not internal account IDs or statuses', () => {
  const account = view('account')
  assert.doesNotMatch(account, /账户\s*ID|账户状态|profile\?\.\s*(?:id|status)\b/)
  assert.match(account, /state\.displayName/)
  assert.match(account, /state\.changePassword/)
  assert.match(account, /v-if="state\.admin"[^>]*>修改用户名/)

  const users = view('users')
  assert.doesNotMatch(users, /用户\s*ID|账号状态|\{\{[^}]*selectedUser\.id|selectedUser\.status|record\.status/)
  assert.match(users, /用户详情 · \$\{state\.selectedUser\?\.username/)
  assert.match(users, /:user-id="state\.selectedUser\.id"/)
  assert.match(users, /state\.openRecharge/)
  assert.match(users, /state\.bindUserActivation/)
})

test('manual recharge displays the selected username without requiring it as input', () => {
  const modal = view('users').match(/<a-modal[^>]*title="手动充值"[\s\S]*?<\/a-modal>/)?.[0] ?? ''
  assert.match(modal, /充值账户：<strong>\{\{ state\.selectedUser\?\.username \}\}/)
  assert.match(modal, /v-model:value="state\.rechargePoints"/)
  assert.match(modal, /v-model:value="state\.rechargeReason"/)
  assert.match(modal, /确认充值/)
  assert.doesNotMatch(modal, /核对用户名|rechargeUsername/)
  const workspace = readFileSync(new URL('../src/workspace/use-workspace.ts', import.meta.url), 'utf8')
  assert.match(workspace, /async function recharge\(\)[\s\S]*?const user = selectedUser\.value[\s\S]*?const username = user\.username[\s\S]*?api\.rechargeUser\(user\.id, username, points, reason, key\)/)
})

test('operator recharge and activation views do not render internal user IDs', () => {
  const recharges = view('recharges')
  assert.doesNotMatch(recharges, /用户\s*ID|\buser_id\b/)
  assert.match(recharges, /\{\{ detail\.username \}\}/)
  assert.match(recharges, /\{\{ reverseRecord\.username \}\}/)
  assert.match(recharges, /@submit\.prevent="state\.reverse"/)

  const activations = view('admin-activations')
  assert.doesNotMatch(activations, /用户\s*ID|RedeemedUserID|IntendedUserID/)
  assert.match(activations, /title="状态"/)
  assert.match(activations, /title="兑换时间"[^\n]*formatBusinessTime\(record\.RedeemedAt\)/)
  assert.match(activations, /@click="exportCodes"/)
})
