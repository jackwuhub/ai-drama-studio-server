import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, parse } from 'vue/compiler-sfc'
import { createRenderer, nextTick } from 'vue'

const read = path => readFileSync(new URL(`../src/${path}`, import.meta.url), 'utf8')
const source = read('components/CredentialValue.vue')

test('credential display renders and copies the entire value without truncation', async t => {
  const value = 'sk-0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ_abcdefgh'
  const writes = []
  const previous = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { async writeText(value) { writes.push(value) } } })
  t.after(() => previous ? Object.defineProperty(navigator, 'clipboard', previous) : Reflect.deleteProperty(navigator, 'clipboard'))
  const { content } = compileScript(parse(source, { filename: 'CredentialValue.vue' }).descriptor, { id: 'credential', inlineTemplate: true })
  const linked = content.replace(/from ['"]vue['"]/g, `from ${JSON.stringify(import.meta.resolve('vue'))}`)
  const ts = (await import('typescript')).default
  const js = ts.transpileModule(linked, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const { default: component } = await import(`data:text/javascript,${encodeURIComponent(js)}`)
  const make = (type, text) => ({ type, text, props: {}, children: [] })
  const renderer = createRenderer({
    createElement: make, createText: text => make('#text', text), createComment: () => make('#comment'),
    setElementText: (node, text) => { node.text = text }, setText: (node, text) => { node.text = text },
    patchProp: (node, name, _, value) => { node.props[name] = value },
    insert: (node, parent) => { node.parent = parent; parent.children.push(node) },
    remove: node => { node.parent.children = node.parent.children.filter(child => child !== node) },
    parentNode: node => node.parent, nextSibling: () => null,
  })
  const root = make('root')
  const app = renderer.createApp(component, { value, label: '完整 API Key' })
  app.component('a-button', { template: '<button><slot /></button>' })
  app.mount(root)
  const block = root.children[0]
  assert.equal(block.children.find(node => node.type === 'code').text, value)
  await block.children.find(node => node.type === 'button').props.onClick()
  await nextTick()
  assert.deepEqual(writes, [value])
  assert.equal(block.children.find(node => node.props.role === 'status').text, '已复制')
  app.unmount()
})

test('credential pages show authorized original values and never substitute a Key or invite prefix as a credential', () => {
  const invites = read('modules/invites/index.vue')
  const keys = read('modules/api-keys/index.vue')
  assert.match(invites, /freshInvite\?\.id === record\.id[^>]+:value="state\.freshInvite\.secret"/)
  assert.match(keys, /<CredentialValue :value="state\.freshKey\.secret" label="完整 API Key"/)
  const table = keys.match(/<a-table\b[\s\S]+?<\/a-table>/)[0]
  assert.match(table, /state\.viewKey\(record\)/)
  assert.match(table, /<a-table-column key="actions" title="操作" fixed="right" :width="190"/)
  assert.match(table, /<div class="key-row-actions">[\s\S]*?>详情<\/a-button>[\s\S]*?>暂停<\/a-button>[\s\S]*?>恢复<\/a-button>[\s\S]*?>删除<\/a-button>/)
  assert.match(keys, /\.key-row-actions\s*\{[^}]*flex-wrap: nowrap;[^}]*white-space: nowrap;/)
  assert.match(table, /title="API Key"[\s\S]*record\.prefix[\s\S]*<KeySecret v-if="state\.profile\?\.id && revealedKeyId === record\.key_id && record\.status !== 'revoked'"/)
  assert.doesNotMatch(table, /CredentialValue|freshKey|record\.secret/)
  assert.doesNotMatch(keys, /查看最近创建的 Key|label="Key ID"/)
  assert.match(keys, /@after-close="state\.freshKey = null"/)
  assert.match(invites, /原文不可找回/)
  for (const view of [invites, keys]) {
    assert.doesNotMatch(view, /data-index="prefix"|\.prefix\s*}}/)
  }
  assert.match(read('modules/admin-activations/index.vue'), /:value="state\.freshActivation" label="完整激活码"/)
  assert.match(read('modules/users/index.vue'), /:value="state\.boundActivationCode" label="完整激活码"/)
})

test('Key details hide the ID without removing creation time and quota metadata', () => {
  const drawer = read('modules/api-keys/index.vue').match(/<a-drawer\b[\s\S]+?<\/a-drawer>/)?.[0]
  assert.ok(drawer)
  assert.match(drawer, /<section[^>]*class="key-detail-credential"[\s\S]*<KeySecret[^>]*:owner-id="state\.profile\.id"[\s\S]*?<\/section>\s*<a-descriptions/)
  for (const label of ['别名', 'Key 状态', '创建时间', '到期时间', '累计限额', '已消耗', '预占', '剩余可用（扣除预占）']) {
    assert.ok(drawer.includes(`label="${label}"`), `missing ${label}`)
  }
  assert.doesNotMatch(drawer, /label="Key ID"|\{\{\s*state\.selectedKey\.key_id\s*\}\}/)
  assert.match(drawer, /state\.openKeyConsumption\(/)
})
