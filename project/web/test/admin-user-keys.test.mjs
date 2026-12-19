import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { compileScript, parse } from 'vue/compiler-sfc'
import { createRenderer, h, nextTick, reactive } from 'vue'
import { ApiClient, ApiError } from '../src/api/client.ts'

const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
const moduleUrl = source => `data:text/javascript,${encodeURIComponent(source)}`
const transpile = source => ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText

test('admin Key API scopes both GETs to the selected user, forwards abort and bypasses cache', async () => {
  const requests = []
  const fetcher = async (url, init) => {
    requests.push({ url, init })
    return Response.json(url.endsWith('/secret') ? { secret: 'sk-fixture' } : { items: [], can_reveal: true })
  }
  const api = new ApiClient('admin', fetcher, '', undefined, false)
  await assert.rejects(api.adminUserKeys('u/id'), { status: 401 })
  api.setToken('operator-token')
  const signal = new AbortController().signal
  assert.deepEqual(await api.adminUserKeys('u/id', signal), { items: [], can_reveal: true })
  assert.deepEqual(await api.adminUserKeySecret('u/id', 'k/id', signal), { secret: 'sk-fixture' })
  const user = new ApiClient('user', fetcher, '', undefined, false)
  user.setToken('user-token')
  await assert.rejects(user.adminUserKeys('u/id'), { status: 404 })
  await assert.rejects(user.adminUserKeySecret('u/id', 'k/id'), { status: 404 })
  assert.deepEqual(requests.map(request => request.url), [
    '/api/v1/admin/users/u%2Fid/api-keys', '/api/v1/admin/users/u%2Fid/api-keys/k%2Fid/secret',
  ])
  for (const { init } of requests) {
    assert.equal(init.method, 'GET')
    assert.equal(init.headers.Authorization, 'Bearer operator-token')
    assert.equal(init.cache, 'no-store')
    assert.equal(init.signal, signal)
    assert.equal(init.body, undefined)
  }
})

test('admin mock separates Key metadata, disclosure permissions, and operation audit', async () => {
  const mockSource = transpile(read('../src/api/mock.ts')).replace(/from ['"]\.\/(client|types|mock-activation-export|mock-usage)(?:\.ts)?['"]/g,
    (_, name) => `from ${JSON.stringify(new URL(`../src/api/${name}.ts`, import.meta.url).href)}`)
  const { createMockApi } = await import(moduleUrl(mockSource))
  const uid = 'demo-downstream'
  const permitted = createMockApi('admin')
  await assert.rejects(permitted.adminUserKeys(uid), { status: 401 })
  permitted.setToken('operator')
  const { items, can_reveal } = await permitted.adminUserKeys(uid)
  assert.equal(can_reveal, true)
  assert.ok(items.every(key => !('secret' in key)))
  const { secret } = await permitted.adminUserKeySecret(uid, items[0].key_id)
  await assert.rejects(permitted.adminUserKeySecret('wrong-user', items[0].key_id), { status: 404 })
  await assert.rejects(permitted.adminUserKeySecret(uid, items[1].key_id), { status: 404 })
  await assert.rejects(permitted.adminUserKeySecret(uid, items[2].key_id), { status: 404 })
  const log = (await permitted.adminOperationLogs()).items
  assert.equal(log.length, 1)
  assert.equal(log[0].action, 'api_key.admin_revealed')
  assert.equal(log[0].resource_id, items[0].key_id)
  assert.ok(!JSON.stringify(log).includes(secret))

  const denied = createMockApi('admin', { canRevealAdminKeys: false })
  denied.setToken('other-operator')
  assert.deepEqual(await denied.adminUserKeys(uid), { items, can_reveal: false })
  await assert.rejects(denied.adminUserKeySecret(uid, items[0].key_id), { status: 403 })
  assert.deepEqual((await denied.adminOperationLogs()).items, [])
})

const imports = {
  vue: import.meta.resolve('vue'),
  '../../api/client': new URL('../src/api/client.ts', import.meta.url).href,
  '../../components/CredentialValue.vue': moduleUrl(`
    import { h } from ${JSON.stringify(import.meta.resolve('vue'))}
    export default { props: ['value'], setup: props => () => h('code', props.value) }
  `),
}
const filename = 'AdminUserKeys.vue'
const descriptor = parse(read(`../src/modules/users/${filename}`), { filename }).descriptor
const { content } = compileScript(descriptor, { id: 'admin-user-keys', inlineTemplate: true })
const { default: AdminUserKeys } = await import(moduleUrl(transpile(content).replace(/from ['"]([^'"]+)['"]/g,
  (_, path) => `from ${JSON.stringify(imports[path])}`)))

function mountPanel(api) {
  const props = reactive({ userId: 'user-1', operatorId: 'operator-1' })
  const make = (type, text) => ({ type, text, props: {}, children: [] })
  const renderer = createRenderer({
    createElement: make, createText: text => make('#text', text), createComment: () => make('#comment'),
    setElementText: (node, text) => { node.text = text }, setText: (node, text) => { node.text = text },
    patchProp: (node, name, _, value) => { node.props[name] = value },
    insert: (node, parent, anchor) => {
      node.parent = parent
      const index = parent.children.indexOf(anchor)
      parent.children.splice(index < 0 ? parent.children.length : index, 0, node)
    },
    remove: node => { node.parent.children = node.parent.children.filter(child => child !== node) },
    parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] || null,
  })
  const root = make('root')
  const app = renderer.createApp({ setup: () => () => h(AdminUserKeys, { api, ...props }) })
  for (const [name, tag] of [['divider', 'h2'], ['tag', 'span'], ['button', 'button']]) {
    app.component(`a-${name}`, { setup: (_, { slots }) => () => h(tag, slots.default?.()) })
  }
  app.component('a-alert', { props: ['message'], setup: (props, { slots }) => () => h('aside', [props.message, slots.action?.()]) })
  app.component('a-table', {
    props: ['dataSource', 'columns'],
    setup: (props, { slots }) => () => {
      const cell = (column, record) => h('td', column.dataIndex ? record[column.dataIndex] : slots.bodyCell?.({ record, column }))
      return h('table', props.dataSource.map(record => h('tr', props.columns.map(column => cell(column, record)))))
    },
  })
  app.mount(root)
  const walk = function* (node) { yield node; for (const child of node.children) yield* walk(child) }
  const text = node => Array.from(walk(node), item => item.text ?? '').join(' ')
  const button = name => [...walk(root)].find(item => item.type === 'button' && text(item).trim() === name)
  const revealButtons = () => [...walk(root)].filter(item => item.type === 'button' && text(item).trim() === '查看原文')
  return { props, text: () => text(root), button, revealButtons, unmount: () => app.unmount() }
}

const flush = async () => { await Promise.resolve(); await nextTick() }
const rows = [
  { key_id: 'key-1', alias: '正常', prefix: 'sk-one', status: 'active' },
  { key_id: 'key-2', alias: '旧版', prefix: 'sk-two', status: 'paused' },
  { key_id: 'key-3', alias: '撤销', prefix: 'sk-three', status: 'revoked' },
]

test('panel requests plaintext only per click, shows one at a time and discards it on hide/user change', async () => {
  const requests = []
  const api = {
    hasSession: () => true,
    adminUserKeys: async () => ({ items: rows, can_reveal: true }),
    adminUserKeySecret: (user, key, signal) => new Promise((resolve, reject) => requests.push({ user, key, signal, resolve, reject })),
  }
  const panel = mountPanel(api)
  await flush()
  assert.match(panel.text(), /正常.*sk-one.*启用.*撤销.*sk-three.*不可找回/)
  assert.equal(panel.revealButtons().length, 2)
  assert.equal(requests.length, 0)
  panel.revealButtons()[0].props.onClick()
  panel.revealButtons()[1].props.onClick()
  assert.equal(requests.length, 1)
  assert.equal(requests[0].user, 'user-1')
  assert.equal(requests[0].key, 'key-1')
  requests[0].resolve({ secret: 'sk-test-plaintext-only-on-demand' })
  await flush()
  assert.match(panel.text(), /sk-test-plaintext-only-on-demand/)
  panel.button('隐藏原文').props.onClick()
  await flush()
  assert.doesNotMatch(panel.text(), /sk-test-plaintext-only-on-demand/)
  panel.revealButtons()[0].props.onClick()
  assert.equal(requests.length, 2)
  panel.props.userId = 'user-2'
  await flush()
  assert.equal(requests[1].signal.aborted, true)
  requests[1].resolve({ secret: 'sk-late-user-one' })
  await flush()
  assert.doesNotMatch(panel.text(), /sk-late-user-one/)
  panel.revealButtons()[1].props.onClick()
  assert.equal(requests[2].user, 'user-2')
  assert.equal(requests[2].key, 'key-2')
  requests[2].reject(new ApiError('NOT_FOUND', 404))
  await flush()
  assert.match(panel.text(), /历史密钥或已撤销，原文不可找回/)
  panel.revealButtons()[0].props.onClick()
  panel.unmount()
  assert.equal(requests[3].signal.aborted, true)
})

test('panel has no reveal actions without permission or after a disclosure is denied', async () => {
  let permission = false
  let requests = 0
  const api = {
    hasSession: () => true,
    adminUserKeys: async () => ({ items: rows, can_reveal: permission }),
    adminUserKeySecret: async () => { requests++; throw new ApiError('not allowed', 403) },
  }
  const panel = mountPanel(api)
  await flush()
  assert.match(panel.text(), /没有查看 API Key 原文的权限/)
  assert.equal(panel.revealButtons().length, 0)
  assert.equal(requests, 0)
  permission = true
  panel.props.operatorId = 'operator-2'
  await flush()
  panel.revealButtons()[0].props.onClick()
  await flush()
  assert.match(panel.text(), /没有查看 API Key 原文的权限/)
  assert.equal(panel.revealButtons().length, 0)
  assert.equal(requests, 1)
  panel.unmount()
})
