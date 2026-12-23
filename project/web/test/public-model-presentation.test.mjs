import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { listingPriceSummary, textListingPrice } from '../src/modules/model-diagnostics/pricing.ts'
import { formatBusinessNumber, formatPriceEstimate } from '../src/shared/business-number.ts'

const shared = new URL('../src/shared/model-catalog.ts', import.meta.url)
const number = new URL('../src/shared/business-number.ts', import.meta.url)
const source = readFileSync(new URL('../src/modules/public-models/presentation.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  .replace(/from ['"]\.\.\/\.\.\/shared\/model-catalog\.ts['"]/, `from ${JSON.stringify(shared.href)}`)
  .replace(/from ['"]\.\.\/\.\.\/shared\/business-number\.ts['"]/, `from ${JSON.stringify(number.href)}`)
const { publicConnectivity, publicModes, publicProtocols, publicPriceView } = await import(`data:text/javascript,${encodeURIComponent(js)}`)

test('operator text price shows the lowest rate without float residue or cache dimensions', () => {
  const row = { status: 'published', pricing_rule: { unit: 'token', per_1000_uncached_input: '0.002', per_1000_output: '0.004', per_1000_cache_read: '0.00001' },
    aicost_billing: { markup_percent: '25' } }
  assert.deepEqual(textListingPrice(row), { downstream: 2, upstream: 1.6, markup: '25' })
  assert.deepEqual(textListingPrice({ ...row, aicost_billing: { channel_markups: { first: '25' } } }), { downstream: 2, upstream: undefined, markup: undefined })
  const sample = { points: '1.25', input_tokens_per_request: 8000, output_tokens_per_request: 2000, requests: 100 }
  assert.deepEqual(textListingPrice({ ...row, published_tiered_estimate: sample }), { downstream: 1.25, upstream: 1, markup: '25' })
  assert.deepEqual(textListingPrice({ ...row, aicost_billing: undefined, price_multiplier: '1.25' }), { downstream: 2, upstream: 1.6, markup: '25' })
  assert.deepEqual(textListingPrice({ ...row, aicost_billing: undefined, price_multiplier: '1' }), { downstream: 2, upstream: 2, markup: '0' })
  assert.deepEqual(textListingPrice({ ...row, group: 'other', execution_group: 'locked', published_tiered_estimate: sample,
    aicost_billing: { channel_markups: { locked: '25', other: '70' } } }), { downstream: 1.25, upstream: 1, markup: '25' })
  const example = textListingPrice({ ...row, pricing_rule: { ...row.pricing_rule, per_1000_uncached_input: '0.000416', per_1000_output: '0.00208' }, aicost_billing: { markup_percent: '30' } })
  assert.equal(formatPriceEstimate(example.upstream), '0.32')
  assert.equal(formatBusinessNumber(example.downstream), '0.416')
  const component = readFileSync(new URL('../src/modules/model-diagnostics/ModelListingPrice.vue', import.meta.url), 'utf8')
  assert.match(component, /text-align: start/)
  assert.doesNotMatch(component, /未缓存|缓存读取|最低参考价|text-align: end/)
})

test('operator tiered list uses the published reference rather than the editor preview', () => {
  const sample = { points: '1.4976', input_tokens_per_request: 8000, output_tokens_per_request: 2000, requests: 100 }
  const { billing, ...expected } = publicPriceView({ unit: 'tiered', rule: '', tiered_estimate: sample })
  const row = { status: 'published', pricing_rule: { unit: 'tiered' }, price_preview: { tiered_sample: { ...sample, points: '9' } } }
  assert.deepEqual(listingPriceSummary({ ...row, published_tiered_estimate: sample }), expected)
  for (const candidate of [row, { ...row, status: 'draft', published_tiered_estimate: sample }]) {
    assert.deepEqual(listingPriceSummary(candidate).rates, [])
    assert.match(listingPriceSummary(candidate).note, /暂无法提供价格预估/)
  }
})

test('operator and public lists display the same saved platform tariff', () => {
  for (const [pricing_rule, rule] of [
    [{ unit: 'request', per_request: '3.190000' }, '约 3.190000 积分 / 次；按实际用量结算'],
    [{ unit: 'second', per_second: '0.350000' }, '约 0.350000 积分 / 秒；按实际用量结算'],
    [{ unit: 'token', per_1000_uncached_input: '0.0123', per_1000_output: '0.0246', per_1000_cache_read: '0' },
      '每 100 万 Token 参考积分：未缓存输入 12.3，输出 24.6，缓存读取 0；按实际用量结算'],
  ]) {
    const operator = listingPriceSummary({ pricing_rule })
    const publicView = publicPriceView({ unit: pricing_rule.unit, rule })
    assert.equal(operator.unitLabel, publicView.unitLabel)
    assert.deepEqual(operator.rates.map(({ label, points }) => ({ label, points: formatBusinessNumber(points) })), publicView.rates)
  }
})

test('public token pricing formats available dimensions and distinguishes zero from unknown', () => {
  const result = publicPriceView({ unit: 'token', rule: '每 100 万 Token 参考积分：未缓存输入 0.001234，输出 123450.678，缓存读取 0，缓存写入 1234.567；按实际用量结算' })
  assert.equal(result.unitLabel, '积分 / 百万 Token')
  assert.deepEqual(result.rates, [{ label: '未缓存输入', points: '0.001234' }, { label: '输出', points: '12.35万' }, { label: '缓存读取', points: '0' }, { label: '缓存写入', points: '1234.57' }])
})

test('public fixed and dynamic prices never display private rules or the preauthorization ceiling', () => {
  assert.deepEqual(publicPriceView({ unit: 'second', rule: '约 12.340000 积分 / 秒；按实际用量结算', max_points: '1000' }).rates, [{ label: '参考价', points: '12.34' }])
  assert.deepEqual(publicPriceView({ unit: 'second', rule: '约 9 积分 / 次' }).rates, [])
  assert.equal(publicPriceView({ unit: 'token', rule: '示例扣费 10.000000 积分，最低 0.000100 积分' }).note, '示例扣费 10 积分，最低 0.0001 积分')
  assert.equal(publicPriceView({ unit: 'token', rule: '示例扣费 12,345.678 积分，最低 1e-7 积分' }).note, '示例扣费 1.23万 积分，最低 0.0000001 积分')
  for (const price of [{ unit: 'tiered', rule: '模拟价格', max_points: '0' }, { unit: 'token', rule: '渠道价 0.1 USD' }]) {
    assert.equal(publicPriceView(price).note, '按实际用量结算；暂无法提供价格预估')
    assert.deepEqual(publicPriceView(price).rates, [])
  }
})

test('capabilities and protocols come from the public contract and match operator wording', () => {
  assert.deepEqual(publicModes({ capability: 'video_generation', modes: ['text_to_video', 'image_to_video', 'image_to_video', 'unknown'] }), ['文生视频', '图生视频'])
  assert.deepEqual(publicModes({ capability: 'image_edit' }), ['图生图'])
  assert.deepEqual(publicModes({ capability: 'video_generation' }), ['视频生成'])
  assert.deepEqual(publicProtocols([{ protocol: 'gemini_generate_content' }, { protocol: 'gemini_generate_content', streaming: true }, { protocol: 'private_protocol' }]),
    [{ label: 'Gemini GenerateContent', streaming: true, async: false }])
  assert.deepEqual(publicConnectivity({ connectivity_rate: 97.349, connectivity_window_minutes: 1440 }), { rate: 97.349, label: '97.35%', window: '近 24 小时', color: 'var(--pro-good)' })
  assert.equal(publicConnectivity({ connectivity_rate: 0 }).label, '0%')
  assert.equal(publicConnectivity({ connectivity_window_minutes: 1440 }), null)
})

test('tiered model displays only the adjusted sample and its fixed assumptions', () => {
  const sample = { points: '0.316800', input_tokens_per_request: 80000, output_tokens_per_request: 20000, requests: 10 }
  const price = { unit: 'tiered', rule: '渠道价 0.288 USD', tiered_estimate: sample }
  const view = publicPriceView(price)
  assert.equal(view.billing, '动态计费')
  assert.deepEqual(view.rates, [{ label: '最低参考价', points: '0.3168 积分 / 100 万 Token' }])
  assert.match(view.note, /短上下文、默认服务档、无缓存：10 次，每次 8万 输入 \+ 2万 输出。仅为示例，实际按用量结算/)
  assert.doesNotMatch(JSON.stringify(view), /渠道|0\.288|USD/)
  for (const invalid of [{ points: '0' }, { points: '1e-3' }, { requests: 11 }, { output_tokens_per_request: 40000 }]) {
    assert.deepEqual(publicPriceView({ ...price, tiered_estimate: { ...sample, ...invalid } }).rates, [])
  }
  assert.deepEqual(publicPriceView({ ...price, unit: 'token' }).rates, [])
})
