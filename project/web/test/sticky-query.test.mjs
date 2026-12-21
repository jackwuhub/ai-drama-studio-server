import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import test from 'node:test'

const source = path => readFileSync(new URL(`../src/${path}`, import.meta.url), 'utf8')

test('table headers scroll with their rows instead of pinning to the workspace navigation', () => {
  for (const view of readdirSync(new URL('../src/', import.meta.url), { recursive: true }).filter(file => file.endsWith('.vue'))) {
    const markup = source(view)
    for (const [table] of markup.matchAll(/<a-table(?=\s|>)(?:"[^"]*"|'[^']*'|[^"'>])*>/g)) {
      assert.doesNotMatch(table, /\s:?sticky(?=\s|=|>)/, view)
      assert.doesNotMatch(table, /:scroll="[^"]*\by\s*:/, view)
    }
  }
  const styles = source('styles/app.css')
  assert.doesNotMatch(styles, /\.ant-table-sticky-holder|\.query-sticky-table/)
  assert.match(styles, /\.pro-header \{ position: sticky/)
})

test('catalogs, invite groups and overview controls keep their regular page layout', () => {
  for (const view of ['skills/index', 'skills/SkillCatalogView', 'admin-referrals/index', 'public-models/index', 'overview/index', 'admin-overview/index']) {
    assert.doesNotMatch(source(`modules/${view}.vue`), /query-pin|StickyQuery|query-sticky-table/, view)
  }
})

test('operation history uses the same filter grid and pagination spacing as record lists', () => {
  for (const view of ['operations', 'users', 'recharges', 'admin-referrals', 'admin-generations', 'wallet']) {
    const markup = source(`modules/${view}/index.vue`)
    assert.match(markup, /<a-form layout="vertical" class="filter-form"/, view)
    assert.match(markup, /<a-row :gutter="12" align="bottom">/, view)
  }
  const operations = source('modules/operations/index.vue')
  assert.match(operations, /class="more"[^>]*>加载更多/)
  assert.doesNotMatch(operations, /operation-filter|more-operations/)
})
