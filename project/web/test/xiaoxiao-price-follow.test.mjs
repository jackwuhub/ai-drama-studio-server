import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'
import { validXiaoxiaoMarkup } from '../src/modules/model-diagnostics/statement-price.ts'
import { omitBlankCacheRates } from '../src/modules/model-diagnostics/token-price.ts'
import { publicationBlocker } from '../src/modules/model-diagnostics/pricing.ts'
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

test('statement markup accepts bounded decimals', () => {
  for (const v of ['', '.1', '-0', '+1', '01', '1.', '1e1', '0.0000001', '10000.000001', '１００']) assert.equal(validXiaoxiaoMarkup(v), false)
  for (const v of ['0', '10', '10000.000000']) assert.equal(validXiaoxiaoMarkup(v), true)
})

test('platform configuration uses operator reference prices and percentage markup', () => {
  const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
  const modal = read('../src/modules/model-diagnostics/ModelOperationsPage.vue')
  const editor = read('../src/modules/model-diagnostics/PlatformPriceEditor.vue')
  assert.match(modal, /加价百分比/)
  assert.match(modal, /price_mode: aicost\.value \? 'platform_manual' as const : 'follow' as const,[\s\S]*pricing_rule: omitBlankCacheRates\(fixedRule[\s\S]*markup_percent: markupInput/)
  assert.doesNotMatch(modal, /xiaoxiaoCatalogPriceEvidence|xiaoxiaoPriceFollow/)
  assert.match(editor, /上游参考价（元）/)
})

test('omitted cache prices stay absent and explicit zero survives price submission', () => {
  const legacy = {unit:'token', per_1000_uncached_input:'1', per_1000_output:'2', per_1000_cache_read:'', per_1000_cache_write:'0'}
  const current = {unit:'token', per_1000000_uncached_input:'1', per_1000000_output:'2', per_1000000_cache_read:'0.00', per_1000000_cache_write:''}
  assert.deepEqual(omitBlankCacheRates(legacy), {unit:'token', per_1000_uncached_input:'1', per_1000_output:'2', per_1000_cache_write:'0'})
  assert.deepEqual(omitBlankCacheRates(current), {unit:'token', per_1000000_uncached_input:'1', per_1000000_output:'2', per_1000000_cache_read:'0.00'})
  assert.equal(legacy.per_1000_cache_read, '')
  const twoRate = {unit:'token', per_1000000_input:'1', per_1000000_output:'2'}
  assert.deepEqual(omitBlankCacheRates(twoRate), twoRate)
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

test('marked prices match the configured percentage without floating point residue', async () => {
  const { markedPrice } = await import('../src/modules/model-diagnostics/statement-price.ts')
  assert.equal(markedPrice('0.845', '30', 14), '1.0985')
  assert.equal(markedPrice('4.225', '30', 14), '5.4925')
  assert.equal(markedPrice('12', '10'), '13.2')
  assert.equal(markedPrice('0', '30'), '0')
  assert.equal(markedPrice('', '30'), undefined)
  assert.equal(markedPrice('1', '-1'), undefined)
})
