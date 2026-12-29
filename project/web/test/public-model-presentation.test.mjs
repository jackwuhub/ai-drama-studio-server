import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { listingPriceRange, listingPriceSummary, textListingPrice } from '../src/modules/model-diagnostics/pricing.ts'
import { formatBusinessNumber, formatPriceEstimate } from '../src/shared/business-number.ts'

const shared = new URL('../src/shared/model-catalog.ts', import.meta.url)
const number = new URL('../src/shared/business-number.ts', import.meta.url)
const source = readFileSync(new URL('../src/modules/public-models/presentation.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  .replace(/from ['"]\.\.\/\.\.\/shared\/model-catalog\.ts['"]/, `from ${JSON.stringify(shared.href)}`)
  .replace(/from ['"]\.\.\/\.\.\/shared\/business-number\.ts['"]/, `from ${JSON.stringify(number.href)}`)
const { publicModes, publicProtocols, publicPriceView } = await import(`data:text/javascript,${encodeURIComponent(js)}`)

test('public media prices omit insignificant decimal zeros', () => {
  assert.deepEqual(publicPriceView({ unit: 'second', rule: '约 14.400000–14.400000 积分 / 秒基础用量；按参数累计' }).rates,
    [{ label: '参考价', points: '14.4' }])
  assert.deepEqual(publicPriceView({ unit: 'second', rule: '约 14.400000–21.600000 积分 / 秒基础用量；按参数累计' }).rates,
    [{ label: '参考价', points: '14.4–21.6' }])
  assert.deepEqual(publicPriceView({ unit: 'second', rule: '约 14.400000 积分 / 秒 起；按参数分档结算' }).rates,
    [{ label: '最低档', points: '14.4 起' }])
})

test('operator price ranges show one price or the configured minimum and maximum', () => {
  const range = pricing_rule => listingPriceRange({ pricing_rule }).range
  assert.equal(range({ unit: 'second', per_second: '12' }), '12')
  assert.equal(range({ unit: 'second', per_second: '12', additive_prices: { dimensions: [
    { field: 'resolution', unit: 'second', rates: { '720p': '0', '1080p': '3' } }
  ] } }), '12–15')
  assert.equal(range({ unit: 'token', per_1000000_input: '0.845', per_1000000_output: '4.225' }), '0.845–4.225')
  assert.equal(range({ unit: 'second', per_second: '12', additive_prices: { dimensions: [
    { field: 'resolution', unit: 'second', rates: {} }
  ] } }), undefined)
})

test('operator text price shows the lowest rate without float residue or cache dimensions', () => {
  const row = { status: 'published', pricing_rule: { unit: 'token', per_1000000_uncached_input: '2', per_1000000_output: '4', per_1000000_cache_read: '0.01' },
    aicost_billing: { markup_percent: '25' } }
  assert.deepEqual(textListingPrice(row), { downstream: 2, upstream: 1.6, markup: '25' })
  assert.deepEqual(textListingPrice({ ...row, aicost_billing: { channel_markups: { first: '25' } } }), { downstream: 2, upstream: undefined, markup: undefined })
  const sample = { points: '1.25', input_tokens_per_request: 8000, output_tokens_per_request: 2000, requests: 100 }
  assert.deepEqual(textListingPrice({ ...row, published_tiered_estimate: sample }), { downstream: 1.25, upstream: 1, markup: '25' })
  assert.deepEqual(textListingPrice({ ...row, aicost_billing: undefined, price_multiplier: '1.25' }), { downstream: 2, upstream: 1.6, markup: '25' })
  assert.deepEqual(textListingPrice({ ...row, aicost_billing: undefined, price_multiplier: '1' }), { downstream: 2, upstream: 2, markup: '0' })
  assert.deepEqual(textListingPrice({ ...row, group: 'other', execution_group: 'locked', published_tiered_estimate: sample,
    aicost_billing: { channel_markups: { locked: '25', other: '70' } } }), { downstream: 1.25, upstream: 1, markup: '25' })
  const example = textListingPrice({ ...row, pricing_rule: { ...row.pricing_rule, per_1000000_uncached_input: '0.416', per_1000000_output: '2.08' }, aicost_billing: { markup_percent: '30' } })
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
    [{ unit: 'token', per_1000000_uncached_input: '12.3', per_1000000_output: '24.6', per_1000000_cache_read: '0' },
      '每 100 万 Token 参考积分：未缓存输入 12.3，输出 24.6，缓存读取 0；按实际用量结算'],
  ]) {
    const operator = listingPriceSummary({ pricing_rule })
    const publicView = publicPriceView({ unit: pricing_rule.unit, rule })
    assert.equal(operator.unitLabel, publicView.unitLabel)
    assert.deepEqual(operator.rates.map(({ label, points }) => ({ label, points: formatBusinessNumber(points) })), publicView.rates)
  }
})

test('operator media listing uses saved platform rates and ignores catalog prices', () => {
  const row = { credential_scope: 'channel:xiaoxiao', capability: 'video_generation', status: 'published',
    pricing_rule: { unit: 'second', per_second: '0.1', additive_prices: { dimensions: [
      { field: 'resolution', unit: 'second', rates: { '720p': '0.2', '1080p': '0.4' } },
    ] } }, xiaoxiao_catalog_rate_estimates: [{ tier: '480p', dimension: 'generation', unit: 'per_second', points: '9' }] }
  const summary = listingPriceSummary(row)
  assert.deepEqual(summary.rates, [{ label: '最低档', points: '0.3' }])
  assert.equal(summary.unitLabel, '积分 / 秒')
  assert.match(summary.note, /按参数累计/)
  assert.deepEqual(listingPriceSummary({ ...row, pricing_rule: undefined }).rates, [])
})

test('video per-request platform rates use the saved unit', () => {
  const summary = listingPriceSummary({ capability: 'video_generation', pricing_rule: { unit: 'request', per_request: '4.18' } })
  assert.deepEqual(summary.rates, [{ label: '参考价', points: '4.18' }])
  assert.equal(summary.unitLabel, '积分 / 次')
})

test('public token pricing formats available dimensions and distinguishes zero from unknown', () => {
  const result = publicPriceView({ unit: 'token', rule: '每 100 万 Token 参考积分：未缓存输入 0.001234，输出 123450.678，缓存读取 0，缓存写入 1234.567；按实际用量结算' })
  assert.equal(result.unitLabel, '积分 / 百万 Token')
  assert.deepEqual(result.rates, [{ label: '未缓存输入', points: '0.001234' }, { label: '输出', points: '12.35万' }, { label: '缓存读取', points: '0' }, { label: '缓存写入', points: '1234.57' }])
})

test('public split tariff omits unconfigured dimensions and preserves a precise cache rate', () => {
  const result = publicPriceView({ unit: 'token', rule: '每 100 万 Token 参考积分：未缓存输入 0，输出 2，缓存读取 0.00000000000001；按实际用量结算' })
  assert.deepEqual(result.rates, [{ label: '未缓存输入', points: '0' }, { label: '输出', points: '2' },
    { label: '缓存读取', points: '0.00000000000001' }])
})

test('input/output-only tariff keeps both per-million rates and exact saved decimal prices', () => {
  const pricing_rule = { unit: 'token', per_1000000_input: '0.00000100000001', per_1000000_output: '123450.12345678901234' }
  const result = publicPriceView({ unit: 'token', rule: '每 100 万 Token 参考积分：输入（含缓存） 0.00000100000001，输出 123450.12345678901234；按实际用量结算' })
  assert.equal(result.unitLabel, '积分 / 百万 Token')
  assert.deepEqual(result.rates, [{ label: '输入（含缓存）', points: '0.00000100000001' }, { label: '输出', points: '123450.12345678901234' }])
  assert.deepEqual(listingPriceSummary({ pricing_rule }).rates, [
    { label: '未缓存输入', points: '0.00000100000001' }, { label: '输出', points: '123450.12345678901234' },
  ])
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

test('statement pricing displays the complete starting estimate and does not claim a confirmed charge', () => {
  const prefix = '以下为起步参考价，不是报价或扣费上限；最终积分以结算为准。'
  const text = publicPriceView({ unit: 'token', provisional: true, max_points: '999',
    rule: prefix + '每 100 万 Token 参考积分：输入（含缓存） 0.169，输出 0.845' })
  assert.equal(text.billing, '按单结算')
  assert.deepEqual(text.rates, [{ label: '输入（含缓存）', points: '0.169' }, { label: '输出', points: '0.845' }])
  assert.match(text.note, /不是报价或扣费上限。每次请求的积分以该请求的结算账单为准；生成结果可先交付。/)
  assert.doesNotMatch(JSON.stringify(text), /999|上游|确认/)
  assert.deepEqual(publicPriceView({ unit: 'second', provisional: true, rule: prefix + '约 0.0308 积分 / 秒' }).rates,
    [{ label: '参考价', points: '0.0308' }])
  assert.deepEqual(publicPriceView({ unit: 'request', provisional: true, rule: '上游账单 ¥9' }).rates, [])
})

test('published but uncallable media stays visible with honest pricing and no call example', () => {
  const price = { unit: 'second', rule: '', starting_points: '0.0315', max_points: '20' }
  const view = publicPriceView(price)
  assert.equal(view.unitLabel, '积分 / 秒')
  assert.deepEqual(view.rates, [{ label: '最低档', points: '0.0315 起' }])
  assert.match(view.note, /不是本次报价或扣费上限/)
  for (const invalid of ['0', '-1', '1e-3', 'bad']) {
    assert.equal(publicPriceView({ ...price, starting_points: invalid }).note, '暂无平台售价')
  }
  assert.deepEqual(publicPriceView({ ...price, unit: 'token' }).rates, [])
  const card = readFileSync(new URL('../src/modules/public-models/PublicModelCard.vue', import.meta.url), 'utf8')
  const page = readFileSync(new URL('../src/modules/public-models/index.vue', import.meta.url), 'utf8')
  assert.match(card, /v-if="model.callable === false">暂不可调用/)
  assert.match(page, /<PublicModelCard v-for="model in cards"/)
  assert.match(page, /<ModelGuide v-if="selectedModel.callable !== false"/)
})

test('resolution-dependent statement pricing displays the exact lowest reference rate and its conditions', () => {
  const prefix = '以下为起步参考价，不是报价或扣费上限；最终积分以结算为准。'
  const rule = prefix + '最低 0.055500000555 积分 / 秒；目录估算按所选分辨率和时长计算。'
  const price = { unit: 'second', provisional: true, rule, max_points: '9.999999' }
  const view = publicPriceView(price)
  assert.equal(view.billing, '按单结算')
  assert.equal(view.unitLabel, '积分 / 秒')
  assert.deepEqual(view.rates, [{ label: '最低参考价', points: '0.055500000555' }])
  assert.deepEqual(publicPriceView({ ...price, rule: rule.replace('0.055500000555', '12345.000000000001') }).rates,
    [{ label: '最低参考价', points: '12345.000000000001' }])
  assert.match(view.note, /按所选分辨率和时长计算。仅为起步参考，不是报价或扣费上限/)
  assert.doesNotMatch(JSON.stringify(view), /9\.999999/)
  for (const invalid of [{ unit: 'request' }, { provisional: false }, { rule: rule.replace('0.055500000555', '-0.0555') }]) {
    assert.deepEqual(publicPriceView({ ...price, ...invalid }).rates, [])
  }
  assert.match(publicPriceView({ ...price, rule: prefix + '按实际用量结算；暂无法提供价格预估' }).note, /暂无法提供价格预估/)
})

test('capabilities and protocols come from the public contract and match operator wording', () => {
  assert.deepEqual(publicModes({ capability: 'video_generation', modes: ['text_to_video', 'image_to_video', 'image_to_video', 'unknown'] }), ['文生视频', '图生视频'])
  assert.deepEqual(publicModes({ capability: 'image_edit' }), ['图生图'])
  assert.deepEqual(publicModes({ capability: 'video_generation' }), ['视频生成'])
  assert.deepEqual(publicProtocols([{ protocol: 'gemini_generate_content' }, { protocol: 'gemini_generate_content', streaming: true }, { protocol: 'private_protocol' }]),
    [{ label: 'Gemini GenerateContent', streaming: true, async: false }])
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

test('text drafts never use catalog estimates as platform prices', () => {
  const row = { credential_scope: 'channel:xiaoxiao', capability: 'text', status: 'draft', xiaoxiao_markup_percent: '10',
    xiaoxiao_catalog_rate_estimates: [{ tier: 'base', dimension: 'input', unit: 'per_1m_tokens', points: '0.1859' }] }
  assert.deepEqual(listingPriceSummary(row).rates, [])
  const saved = listingPriceSummary({ ...row, pricing_rule: { unit: 'token', per_1000000_input: '1', per_1000000_output: '2' } })
  assert.deepEqual(saved.rates, [{ label: '未缓存输入', points: '1' }, { label: '输出', points: '2' }])
})

test('operator listing places upstream reference and markup before the platform sale', () => {
  const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
  const page = read('../src/modules/model-diagnostics/index.vue')
  const reference = read('../src/modules/model-diagnostics/ModelReferencePrice.vue')
  const columns = [...page.matchAll(/key="reference-price" title="上游原始价"[\s\S]*?<\/a-table-column>\s*<a-table-column key="(?:price|cost)" title="平台售价"/g)]
  assert.equal(columns.length, 3)
  assert.match(reference, /markup_percent/)
  assert.match(reference, /unitLabel\.replace\('积分 \/ ', '元 \/ '\)/)
  assert.doesNotMatch(reference, /按售价计算的参考价|元参考价/)
  assert.match(reference, /未记录参考价/)
})
