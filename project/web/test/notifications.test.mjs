import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { effectScope, reactive } from 'vue'

const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
const asModule = js => `data:text/javascript,${encodeURIComponent(js)}`

test('shared feedback notifies at the top right and repeats identical failures after a new attempt', async () => {
  const source = read('../src/components/feedback/notify.ts')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext } }).outputText
  const stub = asModule(`export const calls = [];
    export const notification = Object.fromEntries(['config', 'success', 'error'].map(type => [type, options => calls.push([type, options])]));`)
  const { calls } = await import(stub)
  const linked = js.replace(/from ['"]ant-design-vue['"]/, `from ${JSON.stringify(stub)}`)
    .replace(/from ['"]vue['"]/, `from ${JSON.stringify(import.meta.resolve('vue'))}`)
  const { useWorkspaceNotifications } = await import(asModule(linked))
  const state = reactive({ alert: '', success: '' })
  const scope = effectScope()
  scope.run(() => useWorkspaceNotifications(state))
  try {
    state.alert = '登录失败'
    state.alert = ''
    state.alert = '登录失败'
    state.alert = ''
    state.success = '登录成功'
    state.success = ''
    assert.deepEqual(calls, [
      ['config', { placement: 'topRight', maxCount: 3 }],
      ['error', { message: '登录失败', class: 'pro-notice pro-notice--error', duration: 8 }],
      ['error', { message: '登录失败', class: 'pro-notice pro-notice--error', duration: 8 }],
      ['success', { message: '登录成功', class: 'pro-notice pro-notice--success', duration: 4.5 }],
    ])
  } finally {
    scope.stop()
  }
})

test('both entry pages use the shared layout without inline operation alerts', () => {
  const layout = read('../src/layouts/WorkspaceLayout.vue')
  assert.match(read('../src/App.vue'), /<WorkspaceLayout :domain="domain"/)
  assert.match(layout, /useWorkspaceNotifications\(state\)/)
  for (const view of [layout, ...[
    'components/auth/AuthPanel.vue', 'modules/admin-activations/index.vue',
    'modules/users/index.vue', 'modules/model-diagnostics/index.vue', 'modules/api-keys/index.vue',
  ].map(path => read(`../src/${path}`))]) {
    assert.doesNotMatch(view, /<a-alert\b[^>]*:message="(?:state\.(?:alert|success|rechargeResult)|createError)"/)
  }
})
