import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer, h, nextTick, reactive } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { createMockApi } from '../src/api/mock.ts'

const dataModule = source => `data:text/javascript,${encodeURIComponent(source)}`
const url = new URL('../src/modules/admin-generations/index.vue', import.meta.url)
const { descriptor } = parse(readFileSync(url, 'utf8'), { filename: 'index.vue' })
const { content } = compileScript(descriptor, { id: 'admin-generation-close-test', inlineTemplate: true })
const stub = dataModule('export default { render() { return null } }')
const linked = content.replace(/from ['"]([^'"]+)['"]/g, (_, spec) =>
  `from ${JSON.stringify(spec === 'vue' ? import.meta.resolve('vue') : spec.endsWith('.vue') ? stub : new URL(spec.endsWith('.ts') ? spec : `${spec}.ts`, url).href)}`)
const js = ts.transpileModule(linked, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
const { default: component } = await import(dataModule(js))

test('only unconfirmed tasks can open the close confirmation, which validates and sends the trimmed reason', async t => {
  const make = (type, text = '') => ({ type, text, props: {}, children: [] })
  const renderer = createRenderer({
    createElement: make, createText: text => make('#text', text), createComment: () => make('#comment'),
    setElementText: (node, text) => { node.text = text; node.children = [] }, setText: (node, text) => { node.text = text },
    patchProp: (node, name, _, value) => { node.props[name] = value },
    insert: (node, parent, anchor) => {
      if (node.parent) node.parent.children = node.parent.children.filter(child => child !== node)
      node.parent = parent
      parent.children.splice(anchor ? parent.children.indexOf(anchor) : parent.children.length, 0, node)
    },
    remove: node => { node.parent.children = node.parent.children.filter(child => child !== node) },
    parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] ?? null,
  })
  const task = (id, status, status_reason) => ({ id, status, status_reason, type: 'text' })
  const requests = []
  let rejectClose = true
  const state = reactive({
    adminGenerations: [task('pending', 'submit_unknown'), task('running', 'running'), task('expired', 'expired'), task('closed', 'expired', 'operator_closed')],
    adminGenerationFilters: {}, busy: false, alert: '', formatTime: () => '', formatPoints: () => '',
    api: { adminOverview: async () => ({ stats: null }) },
    closeAdminGeneration: async (id, reason) => {
      requests.push([id, reason])
      if (rejectClose) { state.alert = '该任务当前不能结束'; return false }
      state.adminGenerations[0] = task(id, 'expired', 'operator_closed')
      return true
    },
  })
  const root = make('root')
  const app = renderer.createApp(component, { state })
  for (const name of ['card', 'form', 'row', 'col', 'form-item', 'select', 'select-option', 'input', 'button', 'date-picker', 'space', 'textarea', 'modal', 'drawer', 'alert']) {
    app.component(`a-${name}`, { inheritAttrs: false, render() { return h(`stub-${name}`, this.$attrs, this.$slots.default?.()) } })
  }
  app.component('a-table', { props: ['dataSource'], render() {
    return h('stub-table', this.dataSource.map(record => h('stub-row', { id: record.id }, this.$slots.default().map(column => {
      const slot = column.children?.default
      return slot ? h('stub-cell', slot({ record })) : null
    }))))
  } })
  app.component('a-table-column', {})
  app.mount(root)
  t.after(() => app.unmount())
  const all = (item = root) => [item, ...item.children.flatMap(child => all(child))]
  const text = item => all(item).map(node => node.text).join('').trim()
  const row = id => all().find(node => node.type === 'stub-row' && node.props.id === id)
  const button = (id, label) => all(row(id)).find(node => node.type === 'stub-button' && text(node) === label)
  const modal = () => all().find(node => node.type === 'stub-modal' && node.props.title === '结束任务')
  const confirm = () => modal().props.onOk()
  const edit = async value => { all(modal()).find(node => node.type === 'stub-textarea').props['onUpdate:value'](value); await nextTick() }

  for (const id of ['running', 'expired', 'closed']) assert.equal(button(id, '结束任务'), undefined)
  assert.match(text(row('expired')), /失败/)
  assert.match(text(row('closed')), /失败/)
  button('pending', '结束任务').props.onClick()
  await nextTick()
  assert.equal(modal().props.open, true)
  assert.equal(modal().props['ok-text'], '确认结束')
  assert.match(text(modal()), /不会取消上游请求、退回上游费用或新增用户扣费/)
  assert.deepEqual(requests, [])
  for (const invalid of ['', ' 　\n', '🙂'.repeat(257)]) {
    await edit(invalid)
    assert.equal(modal().props['ok-button-props'].disabled, true)
    await confirm()
  }
  assert.deepEqual(requests, [])
  const reason = '🙂'.repeat(256)
  await edit(` ${reason} `)
  assert.equal(modal().props['ok-button-props'].disabled, false)
  modal().props.onCancel()
  await nextTick()
  assert.equal(modal().props.open, false)
  assert.deepEqual(requests, [])
  button('pending', '结束任务').props.onClick()
  await nextTick()
  assert.equal(modal().props['ok-button-props'].disabled, true)
  await edit(` ${reason} `)
  await confirm()
  assert.equal(modal().props.open, true)
  assert.ok(all(modal()).some(node => node.props.message === '该任务当前不能结束'))
  rejectClose = false
  await confirm()
  assert.deepEqual(requests, [['pending', reason], ['pending', reason]])
  assert.equal(modal().props.open, false)
  assert.equal(button('pending', '结束任务'), undefined)
  button('pending', '查看摘要').props.onClick()
  await nextTick()
  assert.match(text(all().find(node => node.type === 'stub-drawer')), /运营结束/)
})

test('the development fixture reflects a closed task in scoped reads and replays without a duplicate change', async () => {
  const api = createMockApi('admin')
  const [{ id }] = (await api.adminGenerations({ status: 'submit_unknown' })).items
  await assert.rejects(api.closeGeneration(id, '结束验收'), { status: 401 })
  const login = await api.login('operator', 'demo password')
  api.setToken(login.access_token, login.refresh_token)
  const [succeeded] = (await api.adminGenerations({ status: 'succeeded' })).items
  await assert.rejects(api.closeGeneration(succeeded.id, '结束验收'), { status: 409, code: 'GENERATION_NOT_CLOSABLE' })
  const closed = { id, status: 'expired', status_reason: 'operator_closed' }
  assert.deepEqual(await api.closeGeneration(id, '结束验收'), { ...closed, replayed: false })
  assert.deepEqual(await api.closeGeneration(id, '结束验收'), { ...closed, replayed: true })
  assert.deepEqual((await api.adminGenerations({ status: 'submit_unknown' })).items, [])
  const [item] = (await api.adminGenerations({ status: 'expired' })).items
  assert.deepEqual({ id: item.id, status: item.status, status_reason: item.status_reason }, { ...closed, status: 'failed' })
})
