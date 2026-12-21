import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer } from 'vue'

const toModule = source => `data:text/javascript,${encodeURIComponent(source)}`
const src = path => new URL(`../src/${path}.ts`, import.meta.url).href
const imports = {
  vue: import.meta.resolve('vue'),
  '../api': toModule(`export * from '${src('api/types')}'; export * from '${src('api/client')}'`),
  '../api/mock': toModule('export function createMockApi() { return { hasSession: () => false } }'),
  '../api/types': src('api/types'),
  '../shared/sensitive-attempt': src('shared/sensitive-attempt'),
  '../shared/points.ts': src('shared/points'),
  '../shared/business-time.ts': src('shared/business-time'),
  '../utils/referral-groups': src('utils/referral-groups'),
}
const js = ts.transpileModule(readFileSync(new URL(src('workspace/use-workspace')), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText
const { useWorkspace } = await import(toModule(`const env = { VITE_API_MODE: 'mock' };
${js.replaceAll('import.meta.env.', 'env.').replace(/from ['"]([^'"]+)['"]/g, (_, name) => `from ${JSON.stringify(imports[name])}`)}`))

test('new invite and Key receipts survive navigation only within their signed-in workspace session', async t => {
  const originalWindow = globalThis.window, originalDocument = globalThis.document
  globalThis.window = { setInterval() {}, clearInterval() {} }
  globalThis.document = { addEventListener() {}, removeEventListener() {} }
  const apps = new Set()
  t.after(() => {
    for (const app of apps) app.unmount()
    globalThis.window = originalWindow
    globalThis.document = originalDocument
  })
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  function mount() {
    let state
    const app = renderer.createApp({ setup() { state = useWorkspace('user'); return () => null } })
    apps.add(app)
    app.mount({})
    return { state, unmount() { app.unmount(); apps.delete(app) } }
  }
  const { state, unmount } = mount()
  let signedIn = true
  state.profile.value = { id: 'creator' }
  const inviteRows = [], keyRows = []
  const list = rows => async () => ({ items: [...rows] })
  const addInvite = secret => {
    const row = { id: `invite-${inviteRows.length}`, prefix: '******' }
    inviteRows.unshift(row)
    return { ...row, secret }
  }
  const addKey = secret => {
    const row = { key_id: `key-${keyRows.length}`, prefix: 'sk-demo' }
    keyRows.unshift(row)
    return { ...row, secret }
  }
  Object.assign(state.api, {
    hasSession: () => signedIn,
    clearToken: () => { signedIn = false },
    logout: async () => true,
    inviteCodes: list(inviteRows), referrals: list([]),
    keys: list(keyRows), models: list([{ offering_id: 'offer-1' }]),
    deleteKey: async () => {},
    createInviteCode: async () => addInvite('A2BC4D'),
    createKey: async () => addKey('sk-test-original-secret'),
  })
  const fillKey = () => { state.keyAlias.value = 'test'; state.selectedModels.value = ['offer-1'] }

  await state.chooseTab('邀请码')
  await state.makeInvite()
  await state.chooseTab('API Key')
  const submissions = []
  state.api.createKey = async (_alias, ids) => { submissions.push(ids); return addKey('sk-test-original-secret') }
  state.keyAlias.value = 'all models'
  await state.makeKey()
  assert.deepEqual(submissions, [[]])
  fillKey()
  state.api.models = list([])
  await state.loadTab()
  assert.deepEqual(state.selectedModels.value, ['offer-1'])
  await state.makeKey()
  assert.deepEqual(submissions, [[]], 'a stale selection must not silently become all models')
  state.api.models = list([{ offering_id: 'offer-1' }])
  await state.loadTab()
  await state.makeKey()
  assert.deepEqual(submissions, [[], ['offer-1']])
  await state.chooseTab('邀请码')
  assert.equal(state.freshInvite.value.secret, 'A2BC4D')
  assert.equal('secret' in state.inviteCodes.value[0], false)
  await state.chooseTab('API Key')
  assert.equal(state.freshKey.value.secret, 'sk-test-original-secret')
  assert.equal('secret' in state.keys.value[0], false)

  // A response finishing after leaving the view still belongs to this session.
  let finishKey
  state.api.createKey = () => new Promise(resolve => { finishKey = resolve })
  fillKey()
  const pendingKey = state.makeKey()
  state.currentTab.value = '概览'
  finishKey(addKey('sk-test-latest-secret'))
  await pendingKey
  await state.chooseTab('API Key')
  assert.equal(state.freshKey.value.secret, 'sk-test-latest-secret')
  assert.ok(state.keys.value.every(row => !('secret' in row)))
  await state.updateKey(keyRows[0], 'delete')
  assert.equal(state.freshKey.value, null)
  state.api.createKey = async () => addKey('sk-test-logout-secret')
  fillKey()
  await state.makeKey()
  assert.equal(state.freshKey.value.secret, 'sk-test-logout-secret')

  let finishInvite
  await state.chooseTab('邀请码')
  state.api.createInviteCode = () => new Promise(resolve => { finishInvite = resolve })
  const pendingInvite = state.makeInvite()
  signedIn = false // The client loses authentication before the response arrives.
  finishInvite(addInvite('E5FG6H'))
  await pendingInvite
  assert.equal(state.freshInvite.value, null, 'a session-lost response must not replace a receipt')
  assert.equal(state.freshKey.value, null)

  signedIn = true
  state.api.createInviteCode = async () => addInvite('A1B2C3')
  await state.makeInvite()
  assert.equal(state.freshInvite.value.secret, 'A1B2C3')
  await state.logout()
  assert.equal(state.freshInvite.value, null)
  assert.equal(state.freshKey.value, null)

  signedIn = true
  state.profile.value = { id: 'creator' }
  await state.chooseTab('邀请码')
  await state.makeInvite()
  assert.equal(state.freshInvite.value.secret, 'A1B2C3')
  state.api.createInviteCode = () => new Promise(resolve => { finishInvite = resolve })
  const oldOwnersInvite = state.makeInvite()
  state.profile.value = { id: 'different-creator' }
  assert.equal(state.freshInvite.value, null, 'existing receipts must be removed on account replacement')
  finishInvite(addInvite('I7JK8L'))
  await oldOwnersInvite
  assert.equal(state.freshInvite.value, null, 'an earlier account response must not reach the current user')

  const lateInvite = state.makeInvite()
  unmount()
  finishInvite(addInvite('M1NO2P'))
  await lateInvite
  assert.equal(state.freshInvite.value, null)
  const reloaded = mount().state
  assert.equal(reloaded.freshInvite.value, null)
  assert.equal(reloaded.freshKey.value, null)
})
