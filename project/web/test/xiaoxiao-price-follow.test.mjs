import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { ApiClient } from '../src/api/client.ts'
import { previewXiaoxiaoAdvertisedRate, previewXiaoxiaoRate, uncoveredXiaoxiaoAdvertisedRates, validXiaoxiaoMarkup, xiaoxiaoMarkupChange, xiaoxiaoMarkupReference, xiaoxiaoMatchIssueLabel, xiaoxiaoPriceFields, xiaoxiaoPriceRows, xiaoxiaoStatementEstimate } from '../src/modules/model-diagnostics/xiaoxiao-price-follow.ts'
import { availablePriceFields, displayPriceRate, publicationBlocker } from '../src/modules/model-diagnostics/pricing.ts'
import { xiaoxiaoDraftVideoInputs, xiaoxiaoProtocolChoices, xiaoxiaoVideoContract, xiaoxiaoVideoContractFields, xiaoxiaoVideoContractInputs, xiaoxiaoVideoTestInputIssue } from '../src/modules/model-diagnostics/xiaoxiao-catalog.ts'

test('video reference suggestions use the exact catalog media counts', () => {
  const model = { model_id: 'video', upstream_spec: { parameter_evidence: {
    version: 2, endpoints: [{ method: 'POST', path: '/v1/videos' }],
    media: ['image', 'video', 'audio'].map((kind, index) => ({ kind, role: 'reference', max_count: [9, 3, 3][index] })),
  } } }
  const inputs = xiaoxiaoDraftVideoInputs(model, 'video', 'openai_videos')
  assert.deepEqual([...inputs.values()].map(({ name, max_count, required }) => [name, max_count, required]), [
    ['reference_images', 9, false], ['reference_videos', 3, false], ['reference_audios', 3, false],
  ])
  assert.equal(xiaoxiaoDraftVideoInputs(model, 'another', 'openai_videos').size, 0)
})

const saved = { mode: 'fixed', status: 'fixed', revision: 3, config_token: 'original',
  pricing_rule: { unit: 'request', per_request: '2' }, cost_reference: { unit: 'request', per_request: '0.67' } }

test('catalog matching explains unsupported combinations without inventing a reason', () => {
  assert.match(xiaoxiaoMatchIssueLabel('mixed_video_pricing'), /单一计费单位/)
  assert.match(xiaoxiaoMatchIssueLabel('video_contract_unconfirmed'), /尚未完整确认/)
  assert.match(xiaoxiaoMatchIssueLabel('configuration_not_comparable'), /执行与计费匹配/)
  assert.match(xiaoxiaoMatchIssueLabel('video_resolution_rate_mismatch'), /分辨率/)
  assert.equal(xiaoxiaoMatchIssueLabel(undefined), undefined)
  assert.equal(xiaoxiaoMatchIssueLabel('unknown'), undefined)
})

test('explicit bounded decimal markup opts legacy prices into follow; blank preserves and equivalent active markup stays unchanged', () => {
  for (const invalid of ['', '.1', '-0', '+1', '01', '1.', '1e1', '0.0000001', '10000.000001', '１００', 'Infinity']) {
    assert.equal(validXiaoxiaoMarkup(invalid), false, invalid)
    assert.equal(xiaoxiaoMarkupChange(saved, invalid), undefined)
  }
  assert.equal(validXiaoxiaoMarkup('10000.000000'), true)
  assert.equal(xiaoxiaoMarkupChange(saved, '0'), '0')
  assert.equal(xiaoxiaoMarkupChange({ ...saved, markup_percent: '10' }, '10'), '10')
  assert.equal(xiaoxiaoMarkupChange({ ...saved, mode: 'follow', markup_percent: '10' }, '10.000000'), undefined)
  assert.equal(xiaoxiaoMarkupChange({ ...saved, mode: 'follow', markup_percent: '10', reason: 'follow_operator_inactive' }, '10'), '10')
})

test('preview never treats missing rates as zero and exactly truncates decimal rates', () => {
  assert.equal(previewXiaoxiaoRate('0.000003', '49.999999'), '0.000004')
  assert.equal(previewXiaoxiaoRate('0', '9999'), '0')
  assert.equal(previewXiaoxiaoRate('99999999999999.999999', '0.000001'), undefined)
  assert.deepEqual(xiaoxiaoPriceRows(saved, ['per_request'], '12.5'), [{ field: 'per_request', cost: '0.67', current: '2', preview: '0.75375' }])
  const partial = { unit: 'token', per_1000000_input: '0.416' }
  assert.deepEqual(xiaoxiaoPriceRows({ cost_reference: partial }, xiaoxiaoPriceFields(partial), '25', true).map(row => [row.cost, row.preview]),
    [['0.416', '0.52'], [undefined, undefined]])
})

test('explicit input and output are per million, with exact fourteen-place markup and no synthetic cache rates', () => {
  const base_rule = { unit: 'token', per_1000000_input: '0.000003', per_1000000_output: '0.012345' }
  const evidence = { protocol: 'openai_chat', execution_protocol: 'openai_chat', basis: 'token_input_output', base_rule }
  assert.equal(xiaoxiaoMarkupReference(evidence, 'openai_chat'), base_rule)
  for (const wrong of [{ ...evidence, basis: 'token_usage' }, { ...evidence, base_rule: { ...base_rule, per_1000_cache_read: '0' } },
    { ...evidence, base_rule: { ...base_rule, per_1000000_output: undefined } }]) assert.equal(xiaoxiaoMarkupReference(wrong, 'openai_chat'), undefined)
  assert.deepEqual(xiaoxiaoPriceRows({ cost_reference: base_rule }, availablePriceFields(base_rule), '49.999999')
    .map(row => [row.field, displayPriceRate(row.field, row.cost), displayPriceRate(row.field, row.preview)]), [
    ['per_1000000_input', '0.000003', '0.00000449999997'],
    ['per_1000000_output', '0.012345', '0.01851749987655'],
  ])
  assert.equal(previewXiaoxiaoRate('99999999999999.999999', '0.000001', 'per_1000000_input'), undefined)
  assert.equal(previewXiaoxiaoRate('0.000001', '0.000001', 'per_1000000_output'), '0.00000100000001')
})

test('price follow reads and writes an encoded operator offering with both optimistic values', async () => {
  const seen = []
  const api = new ApiClient('admin', async (url, request) => {
    seen.push([url, request.method, request.body && JSON.parse(request.body), request.cache])
    return Response.json(saved)
  }, 'https://example.invalid')
  api.setToken('synthetic-token')
  await api.xiaoxiaoPriceFollow('offering/id')
  await api.xiaoxiaoCatalogPriceEvidence('snapshot/id')
  const payload = { markup_percent: '0', expected_revision: 3, expected_config_token: 'original', expected_catalog_sequence: 5 }
  await api.saveXiaoxiaoPriceFollow('offering/id', payload)
  assert.deepEqual(seen, [
    ['https://example.invalid/api/v1/admin/upstream/models/offering%2Fid/price-follow', 'GET', undefined, 'no-store'],
    ['https://example.invalid/api/v1/admin/upstream/models/snapshots/snapshot%2Fid/price-evidence', 'GET', undefined, 'no-store'],
    ['https://example.invalid/api/v1/admin/upstream/models/offering%2Fid/price-follow', 'PUT', payload, undefined],
  ])
})

test('unified Xiaoxiao policy form uses one configuration save and offers both Chat response modes', () => {
  const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
  const modal = read('../src/modules/model-diagnostics/ModelOperationsPage.vue')
  const probe = read('../src/modules/model-diagnostics/OperatorModelTestModal.vue')
  const dialog = read('../src/modules/model-diagnostics/OperatorModelTestDialog.vue')
  const editor = read('../src/modules/model-diagnostics/PlatformPriceEditor.vue')
  assert.match(modal, /<PlatformPriceEditor[\s\S]*priceDraft/)
  assert.match(editor, /上游账单加价[\s\S]*平台固定价格/)
  assert.match(editor, /参考计费单位[\s\S]*displayedAdditions/)
  assert.match(editor, /v-for="dimension in displayedAdditions"/)
  assert.match(modal, /price_mode: 'fixed'[\s\S]*pricing_rule: normalizedPrice\(fixedRule/)
  assert.match(modal, /<OperatorModelTestModal[\s\S]*:xiaoxiao="xiaoxiao"/)
  assert.match(dialog, /<OperatorModelTestModal[\s\S]*:xiaoxiao="xiaoxiao"/)
  assert.doesNotMatch(modal, /:non-streaming-only="xiaoxiao"/)
  assert.match(probe, /const stream = ref\(!props.xiaoxiao\)/)
  assert.match(probe, /const streamRequested = computed\(\(\) => !props.nonStreamingOnly && stream.value\)[\s\S]*stream: streamRequested.value/)
  assert.match(probe, /v-if="textMode && nonStreamingOnly"[\s\S]*v-else-if="textMode"[\s\S]*<a-switch id="operator-model-test-stream"/)
})

test('markup requires a protocol-matched and supported cost basis', () => {
  const base_rule = saved.cost_reference
  const evidence = { protocol: 'openai_images', execution_protocol: 'openai_images', basis: 'single_output_image', base_rule }
  assert.equal(xiaoxiaoMarkupReference(evidence, 'openai_images'), base_rule)
  assert.equal(xiaoxiaoMarkupReference(evidence, 'openai_image_edit'), undefined)
  assert.equal(xiaoxiaoMarkupReference({ ...evidence, execution_protocol: undefined }, 'openai_images'), undefined)
  assert.equal(xiaoxiaoMarkupReference({ ...evidence, execution_protocol: 'openai_image_edit' }, 'openai_images'), undefined)
  const video = { ...evidence, protocol: 'openai_videos', execution_protocol: 'openai_videos' }
  assert.equal(xiaoxiaoMarkupReference({ ...video, basis: 'per_request' }, 'openai_videos'), base_rule)
  assert.equal(xiaoxiaoMarkupReference({ ...video, basis: 'per_request', execution_protocol: undefined }, 'openai_videos'), undefined)
  const seconds = { unit: 'second', per_second: '0.21' }
  assert.equal(xiaoxiaoMarkupReference({ ...video, basis: 'video_output_seconds', base_rule: seconds }, 'openai_videos'), seconds)
  assert.equal(xiaoxiaoMarkupReference({ ...video, basis: 'video_output_seconds', base_rule: undefined }, 'openai_videos'), undefined)
  assert.equal(xiaoxiaoMarkupReference({ ...evidence, base_rule: undefined }, 'openai_images'), undefined)
})

test('exact resolution rates can be previewed but remain reference-only even on a supported protocol', () => {
  const rates = [
    { resolution:'480p', per_second:'0.0308' }, { resolution:'720p', per_second:'0.0493' },
    { resolution:'768p', per_second:'0.0555' }, { resolution:'960p', per_second:'0.0925' },
    { resolution:'1080p', per_second:'0.1048' },
  ]
  const evidence = { type:'second', protocol:'openai_videos', execution_protocol:'openai_videos', reason:'unsupported_resolution_tier', resolution_rates:rates }
  assert.equal(xiaoxiaoMarkupReference(evidence, 'openai_videos'), undefined)
  assert.equal(previewXiaoxiaoRate(rates[0].per_second, '10.000001', 'per_second', true), '0.033880000308')
})

test('statement pricing accepts the exact catalog wire protocol separately from normalized legacy evidence', () => {
  const base = { unit: 'token', per_1000000_input: '0.169', per_1000000_output: '0.845' }
  const row = { state: 'unconfirmed', protocol: 'openai_chat', statement_protocol: 'openai_chat', provisional_base_rule: base }
  assert.equal(xiaoxiaoMarkupReference(row, 'openai_chat'), undefined)
  assert.equal(xiaoxiaoStatementEstimate(row, 'openai_chat'), base)
  assert.equal(xiaoxiaoStatementEstimate({ ...row, statement_protocol: undefined }, 'openai_chat'), undefined)
  assert.equal(xiaoxiaoStatementEstimate({ ...row, protocol: 'openai_responses' }, 'openai_responses'), undefined)
  assert.equal(xiaoxiaoStatementEstimate({ ...row, protocol: 'openai_image_edit', statement_protocol: 'openai_image_edit', provisional_base_rule: saved.cost_reference }, 'openai_image_edit'), undefined)
  assert.equal(xiaoxiaoStatementEstimate({ ...row, base_rule: { unit: 'request' } }, 'openai_chat'), base)
})

test('structured rates multiply source denominations without arithmetic rounding, including 12-place amounts', () => {
  assert.deepEqual(['0.169', '0.845', '0.00845', '0.338', '1.2675', '0.0169'].map(rate => previewXiaoxiaoAdvertisedRate(rate, '12')),
    ['0.18928', '0.9464', '0.009464', '0.37856', '1.4196', '0.018928'])
  assert.equal(previewXiaoxiaoAdvertisedRate('0.000000000001', '0.000001'), '0.00000000000100000001')
  assert.equal(previewXiaoxiaoAdvertisedRate('3.12000', '0'), '3.12')
  assert.equal(previewXiaoxiaoAdvertisedRate('0.1', undefined), undefined)
  assert.equal(previewXiaoxiaoAdvertisedRate('1e-3', '12'), undefined)
})

test('only matching, unconditional rates are already covered by an executable table', () => {
  const input = { tier:'base', dimension:'input', unit:'per_1m_tokens', rate:'0.4160' }
  const output = { tier:'base', dimension:'output', unit:'per_1m_tokens', rate:'2.08' }
  const baseRule = { unit:'token', per_1000000_input:'0.416', per_1000000_output:'2.08' }
  assert.deepEqual(uncoveredXiaoxiaoAdvertisedRates([input, output], baseRule), [])
  assert.deepEqual(uncoveredXiaoxiaoAdvertisedRates([input, output]), [input, output])
  const conditional = [{ ...input, threshold:'≤272K' }, { ...output, tier:'long_context' },
    { ...input, qualifier:'starting_at' }, { ...output, rate:'2.09' }, { ...output, unit:'per_request' }]
  assert.deepEqual(uncoveredXiaoxiaoAdvertisedRates(conditional, baseRule), conditional)
  const cache = { tier:'base', dimension:'cache_read', unit:'per_1m_tokens', rate:'0.00845' }
  assert.deepEqual(uncoveredXiaoxiaoAdvertisedRates([cache], { unit:'token', per_1000_cache_read:'0.00000845' }), [])
})

test('other channels preserve the backend publication blocker, including 0%', () => {
  const publication_issue = '当前视频协议或结算费率尚未就绪。'
  const pending = { status:'unpublished', credential_scope:'channel:other', can_publish:false, price_ready:false, xiaoxiao_markup_percent:'0', publication_issue }
  assert.equal(publicationBlocker(pending), publication_issue)
  assert.equal(publicationBlocker({ ...pending, pricing_rule:{ unit:'second', per_second:'0.3' } }), publication_issue)
  assert.match(publicationBlocker({ ...pending, publication_issue:undefined }), /加价已保存/)
  assert.doesNotMatch(publicationBlocker(pending), /请先保存平台售价/)
})

test('Xiaoxiao listing remains available without catalog pricing or connectivity', () => {
  assert.equal(publicationBlocker({ credential_scope: 'channel:xiaoxiao', status: 'unpublished',
    can_publish: false, publication_issue: '目录不可用', connectivity_status: 'failed' }), '')
})

test('an exact video contract selects the videos interface and rejects an invalid resolution-duration pair before testing', () => {
  const id = 'Gemini Omni 1.2 Flash'
  const model = { model_id:id, upstream_spec:{ xiaoxiao_video_contract:{ model:id, billing_unit:'second', resolutions:{
    '360p':{ minimum:3, maximum:15 }, '720p':{ minimum:3, maximum:15 }, '1080p':{ minimum:3, maximum:11 },
  }, aspect_ratios:['16:9','9:16'], default_seconds:5, default_resolution:'720p', prompt_max_runes:25000 } } }
  assert.equal(xiaoxiaoProtocolChoices(model, 'video').initial, 'openai_videos')
  assert.equal(xiaoxiaoVideoContract(model, 'gemini omni 1.2 flash', 'openai_videos'), undefined)
  assert.equal(xiaoxiaoVideoContract(model, id, 'gemini_generate_content'), undefined)
  const contract = xiaoxiaoVideoContract(model, id, 'openai_videos')
  const capability = { id:'video_generation', parameters:xiaoxiaoVideoContractFields(contract) }
  assert.match(xiaoxiaoVideoTestInputIssue(contract, capability, { resolution:'1080p', duration_seconds:12 }), /1080p.*3–11/)
  assert.equal(xiaoxiaoVideoTestInputIssue(contract, capability, { resolution:'720p', duration_seconds:12 }), '')
  assert.equal(xiaoxiaoVideoTestInputIssue(contract, capability, {}), '')
})

test('frame-only contracts expose only the required first frame and optional last frame', () => {
  const contract = { model: 'frame-video', frames_only: true, billing_unit: 'second',
    resolutions: { '720p': { minimum: 4, maximum: 15 } } }
  assert.deepEqual(xiaoxiaoVideoContractInputs(contract).map(({ name, required, max_count }) => [name, required, max_count]),
    [['start_frame', true, 1], ['end_frame', false, 1]])
  assert.deepEqual(xiaoxiaoVideoContractInputs({ ...contract, frames_only: false }), [])
})
