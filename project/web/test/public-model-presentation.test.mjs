import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'

const shared = new URL('../src/shared/model-catalog.ts', import.meta.url)
const number = new URL('../src/shared/business-number.ts', import.meta.url)
const source = readFileSync(new URL('../src/modules/public-models/presentation.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  .replace(/from ['"]\.\.\/\.\.\/shared\/model-catalog\.ts['"]/, `from ${JSON.stringify(shared.href)}`)
  .replace(/from ['"]\.\.\/\.\.\/shared\/business-number\.ts['"]/, `from ${JSON.stringify(number.href)}`)
const { operatorPublishedPrice, publicConnectivity, publicModes, publicProtocols, publicPriceView } = await import(`data:text/javascript,${encodeURIComponent(js)}`)

test('operator and public lists share one compact price from the published platform tariff', () => {
  for (const [unit, rule, points, label] of [
    ['request', '约 3.190000 积分 / 次；按实际用量结算', '3.19', '积分 / 次'],
    ['image', '约 0.900000 积分 / 张；按实际用量结算', '0.9', '积分 / 张'],
    ['second', '约 0.350000 积分 / 秒；按实际用量结算', '0.35', '积分 / 秒'],
    ['token', '每 100 万 Token 参考积分：未缓存输入 24.6，输出 12.3，缓存读取 0；按实际用量结算', '12.3', '积分 / 百万 Token'],
    ['token', '每 100 万 Token 参考积分：未缓存输入 0，输出 12.3；按实际用量结算', '0', '积分 / 百万 Token'],
    ['token', '每 100 万 Token 参考积分：输出 12.3，缓存写入 0；按实际用量结算', '12.3', '积分 / 百万 Token'],
  ]) {
    const price = { unit, rule }
    const offering = { status: 'published', published_display_price: price, pricing_rule: { unit: 'request', per_request: '999' },
      price_preview: { upstream_rates: { unit: 'request', per_request: '888' } }, aicost_billing: { markup_percent: '10' } }
    const view = publicPriceView(price, true)
    assert.equal(view.unitLabel, label)
    assert.deepEqual(view.rates, [{ label: '参考价', points }])
    assert.deepEqual(operatorPublishedPrice(offering), view)
    for (const status of ['draft', 'unpublished', 'retired']) assert.deepEqual(operatorPublishedPrice({ ...offering, status }).rates, [])
    assert.deepEqual(operatorPublishedPrice({ ...offering, published_display_price: undefined }).rates, [])
    assert.doesNotMatch(JSON.stringify(view), /起|渠道|上游/)
  }
})

test('compact prices fail closed for cache-only, malformed, unverified or opaque public rules', () => {
  for (const [unit, rule] of [
    ['token', '每 100 万 Token 参考积分：缓存读取 0，缓存写入 1.2；按实际用量结算'],
    ['token', '每 100 万 Token 参考积分：未缓存输入 0.01，未缓存输入 0；按实际用量结算'],
    ['token', '约 2 积分 / 次'], ['request', '9 积分起'], ['second', '报价 5 积分 / 秒'],
  ]) {
    const price = { unit, rule, max_points: '100' }
    const view = publicPriceView(price, true)
    assert.deepEqual(view.rates, [])
    assert.equal(view.note, '按实际用量结算；暂无法提供价格预估')
    assert.deepEqual(operatorPublishedPrice({ status: 'published', published_display_price: price }), view)
  }
  const price = { unit: 'second', rule: '仅支持先用后付；按核对后的源视频实际用量结算，不提供报价或最高扣费预估。' }
  const upscale = publicPriceView(price, true)
  assert.equal(upscale.note, price.rule)
  assert.deepEqual(upscale.rates, [])
  assert.deepEqual(upscale, operatorPublishedPrice({ status: 'published', published_display_price: price }))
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
  assert.equal(publicPriceView({ unit: 'request', rule: '9 积分起' }).note, '按实际用量结算；暂无法提供价格预估')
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
  assert.deepEqual(view.rates, [{ label: '计费示例', points: '0.3168 积分 / 百万 Token' }])
  assert.match(view.note, /短上下文、默认服务档、无缓存：10 次，每次 8万 输入 \+ 2万 输出。仅为示例，实际按用量结算/)
  assert.doesNotMatch(JSON.stringify(view), /渠道|0\.288|USD/)
  const list = publicPriceView(price, true)
  const operatorList = operatorPublishedPrice({ status: 'published', published_display_price: price })
  assert.deepEqual(list, operatorList)
  assert.equal(list.note, '按实际用量结算')
  assert.deepEqual(list.rates, [])
  for (const invalid of [{ points: '0' }, { points: '1e-3' }, { requests: 11 }, { output_tokens_per_request: 40000 }]) {
    assert.deepEqual(publicPriceView({ ...price, tiered_estimate: { ...sample, ...invalid } }).rates, [])
  }
  assert.deepEqual(publicPriceView({ ...price, unit: 'token' }).rates, [])
})
