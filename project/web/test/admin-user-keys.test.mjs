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
  const { createMockApi } = await import('../src/api/mock.ts')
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
  const interactive = () => [...walk(root)].filter(item => ['button', 'a'].includes(item.type))
  return { props, text: () => text(root), button, interactive, unmount: () => app.unmount() }
}

const flush = async () => { await Promise.resolve(); await nextTick() }
const rows = [
  { key_id: 'key-1', alias: '正常', prefix: 'sk-one', status: 'active' },
  { key_id: 'key-2', alias: '旧版', prefix: 'sk-two', status: 'paused' },
  { key_id: 'key-3', alias: '撤销', prefix: 'sk-three', status: 'revoked' },
]

test('panel shows only Key metadata and never exposes a plaintext action, even with disclosure permission', async () => {
  for (const can_reveal of [true, false]) {
    let plaintextRequests = 0
    const panel = mountPanel({
      hasSession: () => true,
      adminUserKeys: async () => ({ items: rows, can_reveal }),
      adminUserKeySecret: async () => { plaintextRequests++; return { secret: 'sk-fixture-plaintext' } },
    })
    await flush()
    assert.match(panel.text(), /正常.*sk-one.*启用.*旧版.*sk-two.*已暂停.*撤销.*sk-three.*已撤销/)
    assert.doesNotMatch(panel.text(), /key-[123]|原文|sk-fixture-plaintext/)
    assert.equal(panel.interactive().length, 0)
    assert.equal(plaintextRequests, 0)
    panel.unmount()
  }
})

test('panel refreshes metadata on user/operator change, aborts stale loads and keeps retry', async () => {
  const requests = []
  const panel = mountPanel({
    hasSession: () => true,
    adminUserKeys: (user, signal) => new Promise((resolve, reject) => requests.push({ user, signal, resolve, reject })),
  })
  assert.equal(requests[0].user, 'user-1')
  panel.props.userId = 'user-2'
  await flush()
  assert.equal(requests[0].signal.aborted, true)
  assert.equal(requests[1].user, 'user-2')
  requests[0].resolve({ items: rows, can_reveal: true })
  requests[1].reject(new ApiError('not allowed', 403))
  await flush()
  assert.match(panel.text(), /没有权限查看该用户的 API Key/)
  assert.doesNotMatch(panel.text(), /sk-one/)
  panel.button('重新加载').props.onClick()
  assert.equal(requests[2].user, 'user-2')
  requests[2].resolve({ items: [rows[1]], can_reveal: false })
  await flush()
  assert.match(panel.text(), /sk-two/)
  panel.props.operatorId = 'operator-2'
  await flush()
  assert.equal(requests[2].signal.aborted, true)
  assert.equal(requests[3].user, 'user-2')
  assert.doesNotMatch(panel.text(), /sk-two/)
  panel.unmount()
  assert.equal(requests[3].signal.aborted, true)
})
