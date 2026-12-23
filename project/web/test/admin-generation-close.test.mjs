import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer, h, nextTick, reactive } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { createMockApi } from './fixtures/mock.ts'

const dataModule = source => `data:text/javascript,${encodeURIComponent(source)}`
const url = new URL('../src/modules/admin-generations/index.vue', import.meta.url)
const { descriptor } = parse(readFileSync(url, 'utf8'), { filename: 'index.vue' })
const { content } = compileScript(descriptor, { id: 'admin-generation-close-test', inlineTemplate: true })
const stub = dataModule('export default { render() { return null } }')
const actionStub = dataModule(`import { h } from ${JSON.stringify(import.meta.resolve('vue'))}; export default { props: ['label'], render() { return h('stub-button', { ...this.$attrs, 'aria-label': this.label }) } }`)
const credentialStub = dataModule(`import { h } from ${JSON.stringify(import.meta.resolve('vue'))}; export default { props: ['value'], render() { return h('span', this.value) } }`)
const linked = content.replace(/from ['"]([^'"]+)['"]/g, (_, spec) =>
  `from ${JSON.stringify(spec === 'vue' ? import.meta.resolve('vue') : spec.endsWith('TableAction.vue') ? actionStub : spec.endsWith('CredentialValue.vue') ? credentialStub : spec.endsWith('.vue') ? stub : new URL(spec.endsWith('.ts') ? spec : `${spec}.ts`, url).href)}`)
const js = ts.transpileModule(linked, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
const { default: component } = await import(dataModule(js))

test('operator task actions gate list refunds and detail-only close and manual settlement', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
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
  const manualRequests = []
  const refundRequests = []
  let streamReads = 0
  let rejectClose = true
  const state = reactive({
    adminGenerations: [task('pending', 'submit_unknown'), { ...task('incomplete', 'submit_unknown', 'response_incomplete'), delivery_status: 'unconfirmed', settlement_status: 'settled', review_reason: 'charged_undelivered' }, task('request-only', 'submit_unknown'), task('running', 'running'), task('expired', 'expired'), { ...task('closed', 'failed', 'operator_closed'), delivery_status: 'closed' }, task('failed', 'failed', 'submit_timeout_unconfirmed'),
      { ...task('refundable', 'succeeded'), username: 'demo-user', refundable: true, actual_charged_points: '12', refunded_points: '2' }],
    adminGenerationFilters: {}, busy: false, alert: '', formatTime: () => '', formatPoints: () => '',
    api: {
      adminOverview: async () => ({ stats: null }),
       adminMediaDetail: async id => ({ id, type: 'text', ...(id === 'incomplete' ? { upstream_request_id: 'ledger-1', can_manually_settle: true }
         : id === 'running' ? (++streamReads === 1 ? { status: 'submitting', delivery_status: 'pending' }
           : { status: streamReads === 2 ? 'submitting' : streamReads === 3 ? 'running' : 'succeeded',
             delivery_status: streamReads < 4 ? 'pending' : 'delivered', upstream_request_id: 'stream-ledger' })
         : id === 'refundable' ? { upstream_bill_verified: true }
         : id === 'request-only' ? { upstream_request_id: 'ledger-2', upstream_bill_verified: 'true' }
        : id === 'pending' && state.adminGenerations[0].status === 'submit_unknown' ? { upstream_request_id: 'ledger-3', can_close: true } : {}) }),
      manuallySettleGeneration: async (id, input) => { manualRequests.push([id, input]); return { status: 'succeeded' } },
    },
    refreshAdminGenerations: async () => {},
    refundAdminGeneration: async (id, reason) => {
      refundRequests.push([id, reason])
      state.adminGenerations.find(task => task.id === id).refundable = false
      return true
    },
    closeAdminGeneration: async (id, reason) => {
      requests.push([id, reason])
      if (rejectClose) { state.alert = '该任务当前不能结束'; return false }
      state.adminGenerations[0] = task(id, 'expired', 'operator_closed')
      return true
    },
  })
  const root = make('root')
  const app = renderer.createApp(component, { state })
  for (const name of ['card', 'form', 'row', 'col', 'form-item', 'select', 'select-option', 'checkbox', 'input', 'button', 'date-picker', 'space', 'textarea', 'modal', 'drawer', 'alert', 'tag']) {
    app.component(`a-${name}`, { inheritAttrs: false, render() { return h(`stub-${name}`, this.$attrs, [this.$slots.default?.(), this.$slots.footer?.()]) } })
  }
  app.component('a-tooltip', { inheritAttrs: false, render() {
    return h('stub-tooltip', this.$attrs, [this.$slots.default?.(), h('stub-tooltip-title', this.$slots.title?.())])
  } })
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
  const button = (id, label) => all(row(id)).find(node => node.type === 'stub-button' && node.props['aria-label'] === label)
  const drawer = () => all().find(node => node.type === 'stub-drawer')
  const detailAction = label => all(drawer()).find(node => node.type === 'stub-button' && text(node) === label)
  const inspectTask = async id => { await button(id, '查看任务详情').props.onClick(); await nextTick() }
  const modal = () => all().find(node => node.type === 'stub-modal' && node.props.title === '结束任务')
  const confirm = () => modal().props.onOk()
  const edit = async value => { all(modal()).find(node => node.type === 'stub-textarea').props['onUpdate:value'](value); await nextTick() }

  const refundModal = () => all().find(node => node.type === 'stub-modal' && node.props.title === '退还积分')
  assert.equal(button('running', '退还积分'), undefined)
  const refund = button('refundable', '退还积分')
  const details = button('refundable', '查看任务详情')
  assert.equal(refund.parent, details.parent)
  assert.equal(refund.parent.children.indexOf(refund), details.parent.children.indexOf(details) + 1)
  refund.props.onClick()
  await nextTick()
  assert.equal(drawer().props.open, false)
  assert.equal(refundModal().props.open, true)
  assert.match(text(refundModal()), /10 积分退回用户 demo-user/)
  assert.equal(refundModal().props['ok-button-props'].disabled, true)
  all(refundModal()).find(node => node.type === 'stub-textarea').props['onUpdate:value'](' 运营补偿 ')
  await nextTick()
  assert.equal(refundModal().props['ok-button-props'].disabled, false)
  await refundModal().props.onOk()
  await nextTick()
  assert.deepEqual(refundRequests, [['refundable', '运营补偿']])
  assert.equal(refundModal().props.open, false)
  assert.equal(button('refundable', '退还积分'), undefined)

  await inspectTask('refundable')
  assert.match(text(drawer()), /上游账单已复核。/)
  assert.doesNotMatch(text(row('refundable')), /上游账单已复核/)
  await inspectTask('request-only')
  assert.doesNotMatch(text(drawer()), /上游账单已复核/)
  drawer().props.onClose()
  await nextTick()

  for (const id of ['running', 'expired', 'closed', 'pending', 'incomplete']) assert.equal(button(id, '结束任务'), undefined)
  assert.match(text(row('expired')), /已过期/)
  assert.match(text(row('closed')), /已关闭，未交付/)
  const tooltip = id => all(row(id)).find(node => node.type === 'stub-tooltip')
  assert.equal(tooltip('pending'), undefined)
  assert.equal(tooltip('incomplete'), undefined)
  assert.equal(tooltip('running'), undefined)
  assert.match(text(tooltip('expired')), /未记录具体失败原因/)
  const failureTooltip = tooltip('failed')
  assert.deepEqual(failureTooltip.props.trigger, ['hover', 'focus'])
  const failureText = all(failureTooltip).find(node => node.props.class === 'cell-ellipsis failure-reason')
  const failureTitle = all(failureTooltip).find(node => node.type === 'stub-tooltip-title')
  assert.equal(failureText.props.tabindex, '0')
  assert.equal(text(failureText), '提交超时，未能确认上游是否受理')
  assert.equal(text(failureTitle), text(failureText))
  await inspectTask('running')
  assert.match(text(drawer()), /任务状态提交中.*暂未记录，自动刷新中/)
  for (const status of ['提交中', '处理中', '已完成']) {
    t.mock.timers.tick(2000)
    await Promise.resolve()
    await nextTick()
    assert.match(text(drawer()), new RegExp(`任务状态${status}.*上游 Request IDstream-ledger`))
  }
  t.mock.timers.tick(4000)
  assert.equal(streamReads, 4, 'terminal detail stops polling')
  await inspectTask('request-only')
  assert.equal(detailAction('结束任务'), undefined)
  assert.equal(detailAction('补录账单'), undefined)
  await inspectTask('incomplete')
  assert.match(text(row('incomplete')), /提交待确认.*已扣费，未交付.*已结算/)
  assert.match(text(drawer()), /复核原因已扣费，未交付/)
  assert.equal(detailAction('结束任务'), undefined)
  assert.equal(modal().props.open, false)
  detailAction('补录账单').props.onClick()
  await nextTick()
  const completion = all().find(node => node.type === 'stub-modal' && node.props.title === '补录账单')
  assert.equal(completion.props.open, true)
  assert.match(text(completion), /ledger-1/)
  assert.match(text(completion), /原始账单，再填写金额（元）/)
  assert.doesNotMatch(text(completion), /确认完成/)
  assert.equal(completion.props['ok-button-props'].disabled, true)
  const amountInputs = all(completion).filter(node => node.type === 'stub-input')
  amountInputs[0].props['onUpdate:value'](' 1.250 ')
  amountInputs[1].props['onUpdate:value']('0.250')
  all(completion).find(node => node.type === 'stub-textarea').props['onUpdate:value'](' 已核对 ')
  await nextTick()
  assert.equal(completion.props['ok-button-props'].disabled, false)
  await completion.props.onOk()
  assert.deepEqual(manualRequests, [['incomplete', { request_id: 'ledger-1', consume_usd: '1.250', refund_usd: '0.250', reason: '已核对' }]])
  assert.match(state.success, /已补录账务证据/)
  assert.doesNotMatch(state.success, /任务已完成/)
  assert.deepEqual(requests, [])
  await inspectTask('pending')
  assert.equal(detailAction('补录账单'), undefined)
  detailAction('结束任务').props.onClick()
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
  detailAction('结束任务').props.onClick()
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
  await inspectTask('pending')
  assert.match(text(drawer()), /运营结束/)
  assert.equal(detailAction('结束任务'), undefined)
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
