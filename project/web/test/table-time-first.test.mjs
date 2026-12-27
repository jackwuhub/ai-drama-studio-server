import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const cases = [
  ['admin-activations/index.vue', '创建时间'],
  ['api-keys/index.vue', '创建时间'],
  ['user-generations/index.vue', '创建时间'],
  ['users/index.vue', '注册时间'],
  ['users/index.vue', '时间'],
  ['users/index.vue', '兑换时间'],
  ['recharges/index.vue', '时间'],
  ['recharges/WechatOrderDetails.vue', '申请时间'],
  ['overview/index.vue', '创建时间'],
  ['invites/index.vue', '绑定时间'],
  ['admin-generations/index.vue', '创建时间'],
  ['wallet/index.vue', '时间'],
  ['wallet/PointsPurchase.vue', '充值时间'],
  ['skills/SkillRunsView.vue', '提交时间'],
]

for (const [file, title] of cases) {
  test(`${file} places ${title} first`, () => {
    const source = readFileSync(new URL(`../src/modules/${file}`, import.meta.url), 'utf8')
    const tables = [...source.matchAll(/<a-table\b[\s\S]*?<\/a-table>/g)]
    const matching = tables.filter(([table]) =>
      [...table.matchAll(/<a-table-column\b[^>]*>/g)].some(([column]) => column.includes(`title="${title}"`)))
    assert.ok(matching.length, 'missing time column')
    for (const [table] of matching) {
      const first = table.match(/<a-table-column\b[^>]*>/)?.[0] ?? ''
      assert.ok(first.includes(`title="${title}"`), `first column: ${first}`)
    }
  })
}
