import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer, h, nextTick, reactive } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { ApiError } from '../src/api/client.ts'

const dataUrl = source => `data:text/javascript,${encodeURIComponent(source)}`
const imports = {
  vue: import.meta.resolve('vue'),
  '../../api/client': new URL('../src/api/client.ts', import.meta.url).href,
  './model-picker': new URL('../src/modules/api-keys/model-picker.ts', import.meta.url).href,
  './KeyModelInfo.vue': dataUrl(`import { h } from ${JSON.stringify(import.meta.resolve('vue'))}; export default { props: ['model'], setup: props => () => h('span', props.model.name) };`),
}
function compile(filename) {
  const source = readFileSync(new URL(`../src/modules/api-keys/${filename}`, import.meta.url), 'utf8')
  const descriptor = parse(source, { filename }).descriptor
  const { content } = compileScript(descriptor, { id: filename, inlineTemplate: true })
  const js = ts.transpileModule(content, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  return dataUrl(js.replace(/from ['"]([^'"]+)['"]/g, (_, path) => `from ${JSON.stringify(imports[path])}`))
}
imports['./KeyModelPicker.vue'] = compile('KeyModelPicker.vue')
const { default: KeyModels } = await import(compile('KeyModels.vue'))

const make = (type, text) => ({ type, text, props: {}, children: [] })
const detach = (node) => { if (node.parent) node.parent.children = node.parent.children.filter(child => child !== node) }
const renderer = createRenderer({
  createElement: make, createText: text => make('#text', text), createComment: () => make('#comment'),
  setElementText: (node, text) => { node.text = text; node.children = [] }, setText: (node, text) => { node.text = text },
  patchProp: (node, name, _, value) => { node.props[name] = value },
  insert: (node, parent, anchor) => {
    detach(node)
    node.parent = parent
    const index = parent.children.indexOf(anchor)
    parent.children.splice(index < 0 ? parent.children.length : index, 0, node)
  },
  remove: detach, parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] || null,
})
const descendants = node => [node, ...node.children.flatMap(descendants)]
const allText = node => descendants(node).map(child => child.text).filter(text => typeof text === 'string').join(' ')
const settle = async () => { await Promise.resolve(); await nextTick() }

function mount(t) {
  const root = make('root')
  const reads = [], writes = [], saved = []
  const props = reactive({
    keyId: 'key-A', ownerId: 'owner-A', alias: '桌面端', pointsLimit: '75.000000', revoked: false, catalogBusy: false, catalogLoaded: true,
    models: [{ offering_id: 'text-1', name: '文字模型' }, { offering_id: 'video-1', name: '视频模型' }],
  })
  const api = {
    hasSession: () => true,
    keyModels: (id, signal) => new Promise((resolve, reject) => reads.push({ id, signal, resolve, reject })),
    updateKeyModels: (id, ids, signal, pointsLimit) => new Promise((resolve, reject) => writes.push({ id, ids, signal, pointsLimit, resolve, reject })),
  }
  const app = renderer.createApp({ setup: () => () => h(KeyModels, { api, ...props, onSaved: (...args) => saved.push(args) }) })
  app.component('a-input', { setup: (_, { attrs }) => () => h('search-input', attrs) })
  app.component('a-button', { setup: (_, { slots }) => () => h('button', slots.default?.()) })
  for (const name of ['a-space', 'a-form-item', 'a-modal']) app.component(name, { setup: (_, { slots }) => () => h('div', slots.default?.()) })
  app.component('a-form', { setup: (_, { slots }) => () => h('form', slots.default?.()) })
  app.component('a-empty', { props: ['description'], setup: props => () => h('p', props.description) })
  app.component('a-skeleton', { render: () => h('div') })
  app.component('a-alert', { props: ['message'], setup: (props, { slots }) => () => h('aside', [props.message, slots.action?.()]) })
  app.mount(root)
  t.after(() => app.unmount())
  const find = (type, predicate = () => true) => descendants(root).find(node => node.type === type && predicate(node))
  const button = text => find('button', node => allText(node) === text)
  const action = label => find('button', node => node.props['aria-label'] === label)
  const click = async node => { node.props.onClick(); await nextTick() }
  const input = label => find('search-input', node => node.props['aria-label'] === label)
  const fill = async (label, value) => { input(label).props['onUpdate:value'](value); await nextTick() }
  const submit = async () => { find('form').props.onSubmit({ preventDefault() {} }); await nextTick() }
  return { root, props, reads, writes, saved, button, action, click, input, fill, submit, find }
}

test('Key edit shares both model panels, retains unavailable ids, and saves a changed limit', async t => {
  const ui = mount(t)
  assert.match(allText(ui.root), /正在加载模型白名单/)
  ui.reads[0].resolve({ allowed_offering_ids: ['text-1', 'old-1'] })
  await settle()
  assert.equal(ui.button('保存修改'), undefined)
  await ui.click(ui.button('编辑 Key'))
  assert.match(allText(ui.root), /可加入模型.*已加入模型/)
  assert.ok(ui.action('移除 文字模型'))
  assert.ok(ui.action('移除 old-1'))
  assert.equal(ui.input('累计积分上限').props.value, '75')
  await ui.fill('累计积分上限', '75.000')
  assert.equal(ui.button('保存修改').props.disabled, true)
  await ui.fill('累计积分上限', '0')
  assert.equal(ui.button('保存修改').props.disabled, true)
  await ui.fill('累计积分上限', '80.125')
  await ui.fill('搜索可加入模型', 'VIDEO-1')
  await ui.click(ui.action('加入 视频模型'))
  await ui.submit()
  assert.deepEqual(ui.writes[0].ids, ['text-1', 'old-1', 'video-1'])
  assert.equal(ui.writes[0].pointsLimit, '80.125')
  assert.equal(ui.button('保存修改').props.disabled, true)
  ui.writes[0].reject(new ApiError('保存冲突', 409, 'CONFLICT', 'test-request'))
  await settle()
  assert.match(allText(ui.root), /保存冲突（请求编号：test-request）/)
  assert.ok(ui.action('移除 视频模型'))
  await ui.submit()
  ui.writes[1].resolve()
  await settle()
  assert.equal(ui.button('保存修改'), undefined)
  assert.deepEqual(ui.saved, [['key-A', 3, '80.125']])

  ui.props.pointsLimit = '80.125000'
  await nextTick()
  await ui.click(ui.button('编辑 Key'))
  await ui.click(ui.action('移除 old-1'))
  await ui.click(ui.action('移除 文字模型'))
  await ui.click(ui.action('移除 视频模型'))
  assert.equal(ui.button('保存修改').props.disabled, true)
  await ui.submit()
  assert.equal(ui.writes.length, 2)

  await ui.click(ui.action('加入 视频模型'))
  await ui.submit()
  assert.deepEqual(ui.writes[2].ids, ['video-1'])
  assert.equal(ui.writes[2].pointsLimit, undefined)
  ui.writes[2].resolve()
  await settle()
  await ui.click(ui.button('编辑 Key'))
  assert.equal(ui.action('移除 old-1'), undefined)
  await ui.fill('累计积分上限', '')
  await ui.submit()
  assert.equal(ui.writes[3].pointsLimit, '')
  assert.deepEqual(ui.writes[3].ids, ['video-1'])
  ui.writes[3].resolve()
  await settle()
  assert.deepEqual(ui.saved.at(-1), ['key-A', 1, ''])
})

test('Key detail retries a failed read and ignores responses across Key or revocation changes', async t => {
  const ui = mount(t)
  ui.props.keyId = 'key-B'
  await nextTick()
  assert.equal(ui.reads[0].signal.aborted, true)
  ui.reads[0].resolve({ allowed_offering_ids: ['old-A'] })
  ui.reads[1].reject(new Error('offline'))
  await settle()
  assert.match(allText(ui.root), /暂时无法加载模型白名单/)
  assert.doesNotMatch(allText(ui.root), /old-A/)
  await ui.click(ui.button('重试'))
  assert.equal(ui.reads[2].id, 'key-B')
  ui.reads[2].resolve({ allowed_offering_ids: ['text-1'] })
  await settle()
  await ui.click(ui.button('编辑 Key'))
  await ui.click(ui.action('加入 视频模型'))
  await ui.submit()
  ui.props.revoked = true
  await nextTick()
  assert.equal(ui.writes[0].signal.aborted, true)
  ui.writes[0].resolve()
  ui.reads[3].resolve({ allowed_offering_ids: ['text-1', 'old-B'] })
  await settle()
  assert.match(allText(ui.root), /此 Key 已删除，白名单仅供查看/)
  assert.match(allText(ui.root), /文字模型.*old-B/)
  assert.doesNotMatch(allText(ui.root), /已保存/)
  assert.deepEqual(ui.saved, [])
  assert.equal(ui.button('编辑 Key'), undefined)
  assert.equal(ui.button('保存修改'), undefined)
})

test('Cancel discards changes, and a catalog failure does not block a limit-only save', async t => {
  const ui = mount(t)
  ui.reads[0].resolve({ allowed_offering_ids: ['old-1'] })
  await settle()
  await ui.click(ui.button('编辑 Key'))
  await ui.fill('累计积分上限', '100')
  await ui.click(ui.action('加入 视频模型'))
  await ui.click(ui.button('取消'))
  assert.equal(ui.writes.length, 0)
  ui.props.catalogLoaded = false
  await nextTick()
  await ui.click(ui.button('编辑 Key'))
  assert.equal(ui.input('累计积分上限').props.value, '75')
  await ui.fill('累计积分上限', '80')
  await ui.submit()
  assert.deepEqual(ui.writes[0].ids, ['old-1'])
  assert.equal(ui.writes[0].pointsLimit, '80')
})
