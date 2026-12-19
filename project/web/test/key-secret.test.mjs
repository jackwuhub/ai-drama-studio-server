import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { compileScript, parse } from 'vue/compiler-sfc'
import { createRenderer, h, nextTick, reactive } from 'vue'
import { ApiError } from '../src/api/client.ts'

const moduleUrl = source => `data:text/javascript,${encodeURIComponent(source)}`
const transpile = source => ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
const loadMock = async () => {
  const js = transpile(readFileSync(new URL('../src/api/mock.ts', import.meta.url), 'utf8'))
  const linked = js.replace(/from ['"]\.\/(client|types|mock-activation-export|mock-usage)(?:\.ts)?['"]/g, (_, name) => `from ${JSON.stringify(new URL(`../src/api/${name}.ts`, import.meta.url).href)}`)
  return (await import(moduleUrl(`import.meta.env = {};\n${linked}`))).createMockApi
}

test('mock keeps recoverable Key secrets out of list and removes them on deletion', async () => {
  const createMockApi = await loadMock()
  const api = createMockApi('user')
  await assert.rejects(api.keySecret('key-demo-001'), { status: 401 })
  api.setToken('mock-user-session')
  await assert.rejects(api.keySecret('key-demo-001'), { status: 404 })
  const first = await api.createKey('first', ['test-model'])
  const second = await api.createKey('second', ['test-model'])
  assert.notEqual(first.key_id, second.key_id)
  assert.notEqual(first.secret, second.secret)
  assert.ok((await api.keys()).items.every(row => !('secret' in row)))
  assert.deepEqual(await api.keySecret(first.key_id), { secret: first.secret })
  await api.keyStatus(second.key_id, 'pause')
  assert.deepEqual(await api.keySecret(second.key_id), { secret: second.secret })
  await api.deleteKey(first.key_id)
  await assert.rejects(api.keySecret(first.key_id), { status: 404 })
  const admin = createMockApi('admin')
  admin.setToken('mock-admin-session')
  await assert.rejects(admin.keySecret(second.key_id), { status: 404 })
})

const imports = {
  vue: import.meta.resolve('vue'),
  '../../api/client': new URL('../src/api/client.ts', import.meta.url).href,
  '../../components/CredentialValue.vue': moduleUrl(`
    import { h } from ${JSON.stringify(import.meta.resolve('vue'))}
    export default { props: ['value'], setup: props => () => h('code', props.value) }
  `),
}
const source = readFileSync(new URL('../src/modules/api-keys/KeySecret.vue', import.meta.url), 'utf8')
const { content } = compileScript(parse(source, { filename: 'KeySecret.vue' }).descriptor, { id: 'key-secret', inlineTemplate: true })
const js = transpile(content)
const { default: KeySecret } = await import(moduleUrl(js.replace(/from ['"]([^'"]+)['"]/g, (_, path) => `from ${JSON.stringify(imports[path])}`)))

test('Key detail renders plaintext automatically and ignores a late response after selection changes', async () => {
  const requests = []
  const api = {
    hasSession: () => true,
    keySecret: (id, signal) => new Promise((resolve, reject) => requests.push({ id, signal, resolve, reject })),
  }
  const props = reactive({ keyId: 'key-1', ownerId: 'owner-1', revoked: false })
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
  const app = renderer.createApp({ setup: () => () => h(KeySecret, { api, ...props }) })
  app.component('a-alert', { props: ['message'], setup: (props, { slots }) => () => h('aside', [props.message, slots.action?.()]) })
  app.component('a-button', { setup: (_, { slots }) => () => h('button', slots.default?.()) })
  app.mount(root)
  const settle = async () => { await Promise.resolve(); await nextTick() }

  assert.equal(requests[0].id, 'key-1')
  assert.equal(root.children[0].props.role, 'status')
  props.keyId = 'key-2'
  await nextTick()
  assert.equal(requests[0].signal.aborted, true)
  assert.equal(requests[1].id, 'key-2')
  requests[0].resolve({ secret: 'sk-late' })
  await settle()
  assert.equal(root.children[0].props.role, 'status')
  requests[1].resolve({ secret: 'sk-original-value-without-truncation' })
  await settle()
  assert.equal(root.children[0].type, 'code')
  assert.equal(root.children[0].text, 'sk-original-value-without-truncation')

  props.keyId = 'legacy-key'
  await nextTick()
  requests[2].reject(new ApiError('Not found', 404))
  await settle()
  assert.match(root.children[0].children[0].text, /只有校验记录，无法显示原文/)

  props.keyId = 'key-3'
  await nextTick()
  props.revoked = true
  await nextTick()
  assert.equal(requests[3].signal.aborted, true)
  assert.equal(requests.length, 4)
  assert.match(root.children[0].children[0].text, /已删除/)

  props.revoked = false
  await nextTick()
  props.ownerId = 'owner-2'
  await nextTick()
  assert.equal(requests[4].signal.aborted, true)
  app.unmount()
  assert.equal(requests[5].signal.aborted, true)
})
