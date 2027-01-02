import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')

test('refund dialog keeps the explanation and validation alert in a spaced stack', () => {
  const dialog = read('../src/modules/recharges/WechatOrderDetails.vue')
  assert.match(dialog, /<div class="wechat-action-body">[\s\S]*<p>成功退款会原路退回微信[^<]*<\/p>\s*<a-alert v-if="refundError"/)
  assert.match(dialog, /\.wechat-action-body\s*\{[^}]*gap:\s*14px;[^}]*padding-block-end:/)
})

test('package form reserves space between conditional validation feedback and actions', () => {
  const dialog = read('../src/modules/recharges/Packages.vue')
  assert.match(dialog, /<a-alert v-if="error"[^>]*\/\>/)
  assert.match(dialog, /<template #footer>[\s\S]*form="package-edit"[\s\S]*保存套餐/)
  assert.match(dialog, /<a-form id="package-edit"[\s\S]*@submit.prevent="saveEditor"/)
})

test('model pricing places validation beside fields and separates wrapped save actions', () => {
  const modal = read('../src/modules/model-diagnostics/ModelOperationsPage.vue')
  const dialog = read('../src/modules/model-diagnostics/ModelOperationsDialog.vue')
  const page = read('../src/modules/model-diagnostics/index.vue')
  assert.match(dialog, /<template #footer><slot name="footer"/)
  assert.match(page, /class="operations-dialog-footer"[\s\S]*role="status"[\s\S]*class="operations-dialog-actions"/)
  assert.match(page, /\.operations-dialog-footer\s*\{[^}]*flex-wrap:wrap;[^}]*gap:14px/)
  const editor = read('../src/modules/model-diagnostics/PlatformPriceEditor.vue')
  assert.match(modal, /:show-errors="priceTouched"/)
  assert.match(editor, /v-if="invalidTokenLabels.length" class="field-error" role="status"/)
  assert.match(editor, /\.token-prices\s*\{[^}]*gap:14px/)

})

test('shared overlay spacing covers both alert-to-text and text-to-alert boundaries', () => {
  const css = read('../src/styles/liquid-glass.css')
  const rule = css.match(/:where\(\.ant-modal-body, \.ant-drawer-body\) > :where\(([^)]+)\) \+ :where\(([^)]+)\)\s*\{([^}]+)\}/)
  assert.ok(rule)
  for (const side of rule.slice(1, 3)) {
    const selectors = side.split(',').map(value => value.trim())
    assert.ok(selectors.includes('.ant-alert'))
    assert.ok(selectors.includes('p'))
  }
  assert.match(rule[3], /margin-block-start:\s*14px/)
})

test('modal content stays within the viewport and its body scrolls', () => {
  const css = read('../src/styles/modal-viewport.css')
  const entry = read('../src/main.ts')
  assert.match(entry, /styles\/modal-viewport\.css/)
  assert.match(css, /\.ant-modal-wrap\s*\{[^}]*overflow:\s*hidden/)
  assert.match(css, /\.ant-modal-wrap \.ant-modal\s*\{[^}]*max-height:\s*calc\(100dvh - 32px\)/)
  assert.match(css, /\.ant-modal-wrap \.ant-modal-content\s*\{[^}]*max-height:\s*calc\(100dvh - 32px\)/)
  assert.match(css, /\.ant-modal-wrap \.ant-modal-body\s*\{[^}]*min-height:\s*0;[^}]*overflow-y:\s*auto/)
})

test('modal actions stay in the footer and submit their associated forms', () => {
  const files = [
    ['account/index.vue', 'account-rename'], ['account/index.vue', 'account-password'],
    ['users/index.vue', 'user-recharge'], ['recharges/index.vue', 'recharge-reverse'],
    ['recharges/Packages.vue', 'package-edit'], ['admin-activations/index.vue', 'activation-create'],
    ['api-keys/index.vue', 'key-create'], ['api-keys/KeyModels.vue', 'key-edit'],
    ['client-releases/index.vue', 'client-release-upload'],
  ]
  for (const [path, id] of files) {
    const source = read('../src/modules/' + path)
    assert.match(source, new RegExp('<a-form[^>]* id="' + id + '"[^>]*@submit.prevent='))
    assert.match(source, new RegExp('<template #footer>[\\s\\S]*?html-type="submit" form="' + id + '"'))
  }
  assert.match(read('../src/styles/modal-viewport.css'), /\.ant-modal-footer:empty\s*\{\s*display:\s*none/)
})
