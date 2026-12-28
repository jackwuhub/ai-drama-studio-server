import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { adminBillingLabel, adminBillingOptions, hasUpstreamRefund, operatorBillingRows, operatorSettlementReason } from '../src/modules/admin-generations/billing-details.ts'

const rowsByLabel = (type, detail) => Object.fromEntries(operatorBillingRows(type, detail).map(({ label, value }) => [label, value]))

test('current model configuration is shown separately from historical task evidence', () => {
  assert.deepEqual(rowsByLabel('video', {
    current_pricing_mode: 'second', current_billing_basis: 'response_usage',
    pricing_mode: 'request', billing_basis: 'original_statement', statement_confirmed: true,
  }), {
    当前模型计费方式: '按秒计费', 当前模型计费依据: '回传计费',
    任务计费方式: '按次计费', 结算依据: '核实结算', 原单账单: '已核对',
  })
  assert.deepEqual(rowsByLabel('image', { current_pricing_mode: 'unknown', pricing_mode: 'image' }), { 计费方式: '按张计费' })
})

test('identical billing settings are shown once and upstream refunds expand only when positive', () => {
  assert.deepEqual(rowsByLabel('text', {
    current_pricing_mode: 'token', pricing_mode: 'token',
    current_billing_basis: 'response_usage', billing_basis: 'response_usage',
  }), { 计费方式: '按 Token 计费', 结算依据: '回传计费', '输入 Token': '未记录', '输出 Token': '未记录', '总 Token': '未记录' })
  assert.equal(hasUpstreamRefund('0.000000'), false)
  assert.equal(hasUpstreamRefund(null), false)
  assert.equal(hasUpstreamRefund('0.001388'), true)
})

test('operator detail preserves exact token counts and distinguishes response from statement evidence', () => {
  const detail = { pricing_mode: 'tiered', billing_basis: 'original_statement', usage_source: 'response', input_tokens: 13031, output_tokens: 58, total_tokens: 13089 }
  const initial = rowsByLabel('text', detail)
  assert.deepEqual(initial, {
    计费方式: '分阶梯计费', 结算依据: '核实结算', 'Token 来源': '生成回传',
    '输入 Token': '13,031', '输出 Token': '58', '总 Token': '13,089',
  })
  assert.equal(rowsByLabel('text', { billing_basis: 'response_usage' })['结算依据'], '回传计费')
  const settled = rowsByLabel('text', { ...detail, statement_confirmed: true, matched_tier: 'standard' })
  assert.equal(settled['原单账单'], '已核对')
  assert.equal(settled['命中阶梯'], 'standard')
  assert.equal(settled['Token 来源'], '生成回传')
})

test('missing token use is not zero; media does not invent token rows', () => {
  const text = rowsByLabel('text', { input_tokens: null, output_tokens: 0 })
  assert.equal(text['输入 Token'], '未记录')
  assert.equal(text['输出 Token'], '0')
  assert.equal(text['总 Token'], '未记录')
  assert.deepEqual(rowsByLabel('image', undefined), {})
  assert.deepEqual(rowsByLabel('video', { pricing_mode: 'second' }), { 计费方式: '按秒计费' })
})

test('detail explains different pending reasons without asserting that missing funds caused them', () => {
  assert.equal(operatorSettlementReason('missing_request_id'), '缺少上游请求 ID，无法自动匹配账单')
  assert.equal(operatorSettlementReason('awaiting_statement'), '等待核对上游账单')
  assert.equal(operatorSettlementReason('awaiting_charge'), '账单已核对，尚未扣款')
  assert.equal(operatorSettlementReason('awaiting_evidence'), '等待核实用量或计费依据')
  assert.equal(operatorSettlementReason('awaiting_final_verification'), '积分已入账，尚未完成原单核实结算')
  assert.equal(operatorSettlementReason('unknown'), undefined)
})

test('drawer keeps media and money in context with a separate retry control', () => {
  const vue = readFileSync(new URL('../src/modules/admin-generations/index.vue', import.meta.url), 'utf8')
  assert.match(vue, /<a-descriptions v-if="mediaDetail" title="计费明细"/)
  assert.match(vue, /<GenerationParameters v-if="mediaDetail && inspectedTask\.type !== 'text'"/)
  assert.match(vue, /待扣积分[\s\S]*实扣积分|实扣积分[\s\S]*待扣积分/)
  assert.match(vue, /\.billing-read-error \{[^}]*gap: 14px/)
  assert.match(vue, /billing_stage: detail\.billing_stage \?\? task\.billing_stage/)
  assert.match(vue, /settlement_status: detail\.settlement_status \?\? task\.settlement_status/)
})

test('operator billing stages use the four requested labels', () => {
  assert.deepEqual(adminBillingOptions.map(option => option.label), ['全部账务状态', '待计费', '待核实', '已完成', '已终止'])
  for (const [billing_stage, label] of [['awaiting_calculation', '待计费'], ['awaiting_accounting', '待核实'], ['settled', '已完成'], ['failed', '已终止'], ['not_applicable', '—']]) {
    assert.equal(adminBillingLabel({ billing_stage, settlement_status: 'processing' }), label)
  }
  assert.equal(adminBillingLabel({ billing_stage: 'not_applicable', settlement_status: 'not_applicable', delivery_status: 'failed' }), '已终止')
})
