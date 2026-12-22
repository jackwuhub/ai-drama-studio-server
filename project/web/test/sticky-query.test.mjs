import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import test from 'node:test'

const source = path => readFileSync(new URL(`../src/${path}`, import.meta.url), 'utf8')

test('workspace tables share one navigation dock without per-table sticky headers', () => {
  for (const view of readdirSync(new URL('../src/', import.meta.url), { recursive: true }).filter(file => file.endsWith('.vue'))) {
    const markup = source(view)
    for (const [table] of markup.matchAll(/<a-table(?=\s|>)(?:"[^"]*"|'[^']*'|[^"'>])*>/g)) {
      assert.doesNotMatch(table, /\s:?sticky(?=\s|=|>)/, view)
      assert.doesNotMatch(table, /:scroll="[^"]*\by\s*:/, view)
    }
  }
  const layout = source('layouts/WorkspaceLayout.vue')
  const dock = source('layouts/workspace-table-header.ts')
  assert.match(layout, /useWorkspaceTableHeader\(workspaceContent, workspaceColumnHeader\)/)
  assert.match(layout, /class="workspace-column-header" aria-hidden="true" inert/)
  assert.match(dock, /ant-modal, \.ant-drawer[\s\S]*data-local-table-scroll/)
  assert.match(dock, /head\.top <= bounds\.bottom && body && body\.bottom > bounds\.bottom/)
  assert.match(dock, /rail\.scrollLeft = Math\.max\(0, visibleStart - tableRect\.left\)/)
  assert.match(dock, /const width = Math\.min\(end, tableRect\.right\) - visibleStart/)
  const styles = source('styles/app.css')
  assert.doesNotMatch(styles, /\.ant-table-sticky-holder|\.query-sticky-table/)
  assert.match(styles, /\.pro-header \{ position: sticky/)
  assert.match(styles, /\.workspace-column-header \{[^}]*top: 50%; translate: 0 -50%/)
  assert.match(styles, /\.pro-header\[data-workspace-columns-docked\] > \.workspace-column-header \{ display: block;/)
  assert.match(styles, /\.pro-header\[data-workspace-columns-docked\] > :is\(\.pro-header-left, \.pro-header-right\) \{ display: none;/)
  assert.match(styles, /@media \(max-width: 900px\) \{[\s\S]*?\.pro-header\[data-workspace-columns-docked\] > \.pro-header-left \{\s*display: flex;/)
  assert.match(dock, /--workspace-mobile-dock-inset/)
  assert.match(source('modules/overview/DailyTrend.vue'), /<table[^>]+data-local-table-scroll/)
  assert.doesNotMatch(styles, /\.pro-content \.ant-table-container \{ overflow-x: auto/)
  assert.match(dock, /header\.setAttribute\('data-workspace-columns-docked', ''\)/)
  assert.match(dock, /header\.removeAttribute\('data-workspace-columns-docked'\)/)
  assert.match(styles, /\.workspace-column-header :is\(\.ant-table-wrapper,[^)]+th, td\) \{\s*background: transparent;\s*border: 0;\s*box-shadow: none;/)
  assert.match(styles, /@media \(prefers-reduced-motion: no-preference\) \{\s*\.pro-header\[data-workspace-columns-docked\] > \.workspace-column-header \{\s*animation: workspace-header-content-in/)
})

test('catalogs, invite groups and overview controls keep their regular page layout', () => {
  for (const view of ['skills/index', 'skills/SkillCatalogView', 'admin-referrals/index', 'public-models/index', 'overview/index', 'admin-overview/index']) {
    assert.doesNotMatch(source(`modules/${view}.vue`), /query-pin|StickyQuery|query-sticky-table/, view)
  }
})

test('both workspaces pin action columns and share text-only semantic actions', () => {
  const views = readdirSync(new URL('../src/modules/', import.meta.url), { recursive: true }).filter(file => file.endsWith('.vue'))
  const actions = views.flatMap(view => [...source(`modules/${view}`).matchAll(/<a-table-column\b[^>]*\btitle="(?:结果)?操作"[^>]*>/g)].map(match => [view, match[0]]))
  assert.ok(actions.length >= 12)
  for (const [view, column] of actions) {
    assert.match(column, /fixed="right"/, view)
    assert.match(column, /:width="\d+"/, view)
  }
  for (const view of views) {
    for (const [table] of source(`modules/${view}`).matchAll(/<a-table(?=\s|>)[\s\S]*?<\/a-table>/g)) {
      assert.doesNotMatch(table, /<a-button\b[^>]*\btype="(?:link|text)"/, view)
    }
  }
  assert.match(source('modules/model-diagnostics/index.vue'), /<TableAction label="查看原因" tone="view"/)
  assert.match(source('modules/api-keys/index.vue'), /<TableAction[^>]+显示完整密钥[^>]+tone="view"[^>]+:aria-expanded=/)
  const action = source('components/TableAction.vue')
  assert.doesNotMatch(action, /@ant-design\/icons-vue|shape="circle"|#icon/)
  assert.match(action, /tone === 'view' \? 'default' : 'primary'/)
  assert.doesNotMatch(action + source('styles/liquid-glass.css'), /table-action-outline/)
  assert.match(action, /:danger="tone === 'danger'"/)
  assert.match(action, /\{\{ text \?\? label \}\}/)
  assert.match(source('App.vue'), /:render-empty="workspaceEmpty"/)
  assert.doesNotMatch(source('styles/app.css'), /operator-glass-task-card/)
})

test('record lists share the filter grid and pagination spacing', () => {
  for (const view of ['users', 'recharges', 'admin-generations', 'wallet']) {
    const markup = source(`modules/${view}/index.vue`)
    assert.match(markup, /<a-form layout="vertical" class="filter-form"/, view)
    assert.match(markup, /<a-row :gutter="12" align="bottom">/, view)
    assert.match(markup, /class="more"[^>]*>加载更多/, view)
  }
})
