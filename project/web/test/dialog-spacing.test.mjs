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
  assert.match(dialog, /<div class="package-form-ending">\s*<a-alert v-if="error"[^>]*\/\>\s*<a-space wrap>[\s\S]*保存套餐/)
  assert.match(dialog, /\.package-form-ending\s*\{[^}]*display:\s*grid;[^}]*gap:\s*14px/)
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
