import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer, nextTick, reactive } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { channelRate, compareChannelPrices, lowestPricedChannel, modelTestBlocker, priceEditBlocker, pricedChannels, publicationBlocker, validMarkup } from '../src/modules/model-diagnostics/pricing.ts'
import { modeSummary, publicModelParameters } from '../src/shared/model-catalog.ts'

const publicPage = readFileSync(new URL('../src/modules/public-models/index.vue', import.meta.url), 'utf8')
const keyPage = readFileSync(new URL('../src/modules/api-keys/index.vue', import.meta.url), 'utf8')
const modelPage = readFileSync(new URL('../src/modules/model-diagnostics/index.vue', import.meta.url), 'utf8')
const tieredPreview = readFileSync(new URL('../src/modules/model-diagnostics/TieredPricePreview.vue', import.meta.url), 'utf8')

test('empty public models distinguish unpublished offerings from absent upstream models', () => {
  assert.match(publicPage, /publicModelsLoaded[^>]*当前暂无上架模型/)
  assert.match(keyPage, /modelCatalogLoaded && !state\.models\.length[^>]*当前暂无可用于创建 API Key 的上架模型/)
  assert.match(keyPage, /可用模型未加载成功。/)
  assert.match(keyPage, /modelCatalogLoaded && selection\.value\.selected\.length > 0/)
})

test('model configuration shows upstream information and supports pricing and availability', () => {
  assert.match(modelPage, /title="上游说明"/)
  assert.match(modelPage, /title="分组价格"/)
  assert.match(modelPage, /text: '文本', image: '图片', video: '视频'/)
  assert.match(modelPage, /title="配置平台售价"/)
  assert.match(modelPage, /key="connectivity" :title="connectivityTitle"/)
  assert.match(modelPage, /props\.state\.upstreamModelStatistics\?\.models\.map\(item => \[item\.model_name, item\]\)/)
  assert.match(modelPage, /item\?\.success_rate_available === true/)
  assert.match(modelPage, /<ModelIcon :model-id="record.model_id"/)
  assert.match(publicPage, /<ModelIcon :model-id="model.id"/)
  assert.match(modelPage, /class="model-id">\{\{ record\.model_id \}\}/)
  assert.match(modelPage, /table-layout="fixed" :scroll=/)
  assert.match(modelPage, /<details v-else class="model-description">/)
  assert.match(modelPage, /-webkit-line-clamp: 2/)
  assert.match(modelPage, /grid-template-columns: 72px 42px/)
  assert.match(modelPage, /:show-info="false"/)
  assert.match(modelPage, /state\.saveUpstreamPriceDraft\(editor\.publicId, \{/)
  assert.match(modelPage, /priceEditBlocker\(props\.state\.upstreamSnapshot\?\.source_scope === AICOST_PRIMARY_SCOPE/)
  assert.match(modelPage, /上游最低估算/)
  assert.match(modelPage, /实际执行/)
  assert.match(modelPage, /label="AICost 模型 ID">\s*<span[^>]+>\s*<ModelIcon :model-id="priceEditor\.row\.model_id" :upstream="priceEditor\.row\.catalog\?\.upstream_spec\.icon" \/>\s*<span class="model-id">\{\{ priceEditor\.row\.model_id \}\}/)
  assert.doesNotMatch(modelPage, /v-model:value="priceEditor\.(publicId|capability)"/)
  assert.match(modelPage, /channelRate\(channel, field\)/)
  assert.match(modelPage, /<details>\s*<summary>.*个有报价的渠道/)
  assert.match(modelPage, /title="AICost 变更提醒"/)
  assert.match(modelPage, /state\.setUpstreamOfferingEnabled\(item\.offering_id, false\)/)
  assert.match(modelPage, /@confirm="enableOffering\(item\)"/)
  assert.doesNotMatch(modelPage, /已上架 · 未开放调用|api\.modelPreflight/)
  assert.match(modelPage, /<TieredPricePreview[^>]+compact/)
  assert.match(tieredPreview, /示例 · 约 100 万 Token/)
  assert.match(tieredPreview, /<details v-if="!compact[^>]+>\s*<summary>查看计费依据/)
  assert.match(modelPage, /catalog_category_override\) return '此型号仅调整目录分类/)
  assert.match(modelPage, /title="查看平台售价"/)
  assert.match(modelPage, /const unit = row\.catalog\?\.billing_unit/)
  assert.match(modelPage, /previousUnit: savedUnit !== unit \? savedUnit : undefined/)
  assert.match(modelPage, /@click="openTest\(item\)">测试模型/)
  assert.match(modelPage, /<OperatorModelTestModal v-if="testEditor"/)
  assert.match(modelPage, /<a-progress/)
  assert.match(modelPage, /v-if="change\.kind === 'added'"[^>]*\s*:title="[^"]*" @click="addModel/)
  assert.match(modelPage, /@click="acknowledgeChange\(change\.id\)">关闭/)
  assert.match(modelPage, /compareChannelPrices\(change\.before_pricing, change\.after_pricing\)/)
  assert.doesNotMatch(modelPage, /同步目录|目录快照|JSON 对象/)
  assert.doesNotMatch(modelPage, /submitModelReview|DraftProbe|实测|审核通过|拒绝审核|test_passed|test_total/)
})

test('model category totals count unfiltered model rows and fixed edges leave the details scrollable', () => {
  assert.match(modelPage, /:tab="`\$\{typeLabels\[type\]\} \(\$\{categoryCounts\[type\]\}\)`"/)
  assert.match(modelPage, /key="model"[^>]*fixed="left"/)
  assert.match(modelPage, /key="offerings"[^>]*title="操作" fixed="right"/)
  assert.match(modelPage, /@container catalog-card[\s\S]*--catalog-model-width: clamp\([\s\S]*--catalog-actions-width: clamp\(/)
})

test('model identity icons are shared across task and diagnostic displays', () => {
  for (const module of ['admin-generations', 'overview']) {
    const page = readFileSync(new URL(`../src/modules/${module}/index.vue`, import.meta.url), 'utf8')
    assert.match(page, /<ModelIcon :model-id="record\.model_id \|\| record\.model" :upstream="record\.icon" \/>\s*<span(?: [^>]*)?>\{\{ record\.model \}\}<\/span>/)
  }
  assert.match(modelPage, /<ModelIcon :model-id="change\.model_id" :upstream="change\.icon"/)
  assert.match(modelPage, /<ModelIcon :model-id="selectedRow\.model_id" :upstream="selectedRow\.catalog\?\.upstream_spec\.icon"/)
  assert.match(modelPage, /<ModelIcon :model-id="savedPrice\.offering\.model_id" :upstream="savedCatalogModel\?\.upstream_spec\.icon"/)
})

test('operator rows keep one status pill and move protocol details into the drawer', () => {
  const modelColumn = modelPage.match(/<a-table-column key="model"[\s\S]*?<\/a-table-column>/)?.[0] ?? ''
  const actionsColumn = modelPage.match(/<a-table-column key="offerings"[\s\S]*?<\/a-table-column>/)?.[0] ?? ''
  assert.equal((modelColumn.match(/<a-tag/g) ?? []).length, 1)
  assert.doesNotMatch(modelColumn, /configured_api|advertised_protocols|v-for/)
  assert.match(modelColumn, /查看能力/)
  assert.match(modelPage, /title="模型能力详情"[\s\S]*平台可配置[\s\S]*当前公开接口/)
  assert.doesNotMatch(actionsColumn, /configurableTextWires|配置.*Responses|配置.*Gemini/)
  assert.match(actionsColumn, /v-if="!modelTestBlocker\(item\)"[^>]*@click="openTest\(item\)">测试模型/)
  assert.match(actionsColumn, /v-else[^>]*@click="openTest\(item\)">测试记录/)
  assert.match(modelPage, /:model-id="testEditor\.modelId"\s+:icon="testEditor\.icon" :blocker="testEditor\.blocker"/)
  assert.doesNotMatch(actionsColumn, /\{\{ item\.public_model_id \}\}|offeringStatus\(|executionGroup\(/)
})

test('offering pricing submits one explicit markup and previews all channels in yuan', () => {
  const priceModal = modelPage.match(/<a-modal[^>]*title="配置平台售价"[\s\S]*?<\/a-modal>/)?.[0] ?? ''
  assert.equal((modelPage.match(/suffix="%"/g) ?? []).length, 1)
  assert.match(priceModal, /v-model:value="priceEditor\.markupPercent"[^>]*suffix="%"/)
  assert.match(priceModal, /disabled: state\.busy \|\| !editorMarkupValid/)
  assert.match(priceModal, /<th>上游估算成本（元）<\/th><th>平台估算售价（元）<\/th>/)
  assert.match(priceModal, /v-for="rate in editorPrices"/)
  assert.match(priceModal, /<TieredPricePreview v-if="priceEditor\.unit === 'tiered'[^>]*:markup="editorMarkup"/)
  assert.match(tieredPreview, /row\.example\.total \* factor/)
  assert.match(modelPage, /markupPercent: offering\?\.aicost_billing\?\.markup_percent \?\? ''/)
  assert.match(modelPage, /\{\{ savedPrice\.offering\.aicost_billing\.markup_percent \}\}%/)
  assert.match(modelPage, /editorMarkupValid\.value \? 1 \+ Number\(editorMarkup\.value\) \/ 100 : undefined/)
  assert.match(modelPage, /channelPrices\(editor\.row\)\.flatMap\(channel =>\s+channelRates\(channel, editor\.unit, factor\)/)
  assert.match(modelPage, /if \(!editor \|\| props\.state\.busy \|\| !editorMarkupValid\.value \|\| cnyPerUSD\.value !== 1\) return/)
  assert.match(modelPage, /expectedVersion: offering\?\.version \?\? 0/)
  assert.match(modelPage, /expected_version: editor\.expectedVersion,\s+capability: editor\.capability, markup_percent: editorMarkup\.value/)
  assert.match(modelPage, /state\.formatPoints\(savedPrice\.offering\.pricing_rule\[field\]\)/)
  assert.match(priceModal, /1 元 = 1 积分，不做汇率换算/)
  assert.doesNotMatch(priceModal, /formatPoints|US\$/)
  assert.doesNotMatch(modelPage, /upstreamMarkup\(|saveUpstreamMarkup\(|default_(markup_percent|price_multiplier)|quota_per_usd|channel_markups/)
})

test('user model detail is read-only and never requests quotes or submits jobs', () => {
  assert.match(publicPage, /title="模型详情"/)
  assert.match(publicPage, /<ModelPrice :price="selectedModel.price"/)
  assert.doesNotMatch(publicPage, /api\.|<a-form|获取报价|提示词|提交生成|公开参数名/)
  assert.match(publicPage, /<ModelGuide[^>]+:model="selectedModel"/)
  assert.equal(modeSummary(['text_to_image', 'image_to_image', 'text_to_image', 'unknown']), '文生图、图生图')
  assert.deepEqual(publicModelParameters({ count: { minimum: 5, maximum: 30 }, stream: true, quality: { values: ['auto', 'internal'] }, internal_cost: 2 }, text => text === 'internal' ? '' : text), [
    { key: 'stream', label: '流式响应', value: '支持' }, { key: 'count', label: '时长（秒）', value: '5–30' }, { key: 'quality', label: '质量', value: 'auto' },
  ])
})

const image = {
  model_id: 'demo-image', capability: 'image_generation', billing_unit: 'request', upstream_spec: {},
  channel_prices: [{ group: 'standard', usd_rates: { per_request: '0.4' } }],
}
const draft = { public_model_id: 'demo-image', status: 'draft', pricing_rule: { unit: 'request', per_request: '0.4' } }

async function loadModelSetup(state) {
  // Tests can override the live list to exercise pricing-only and historical
  // entries independently from the list returned by AiCost.
  state.upstreamSnapshot ??= { id: 'snapshot-demo', source_scope: 'primary-token' }
  state.api ??= { upstreamModelVisibility: async () => ({ model_ids: Object.values(state.upstreamCatalog ?? {}).flat().map(model => model.model_id) }) }
  const sfcUrl = new URL('../src/modules/model-diagnostics/index.vue', import.meta.url)
  const { descriptor } = parse(modelPage, { filename: 'model-diagnostics/index.vue' })
  const script = compileScript(descriptor, { id: 'model-diagnostics-test' }).content
  const js = ts.transpileModule(script, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const linked = js.replace(/^import (\w+) from ['"]\.\.?\/[^'"]+\.vue['"];?$/gm, 'const $1 = {};')
    .replace(/from ['"](vue|\.\.?\/[^'"]+)['"]/g, (_, name) => `from ${JSON.stringify(name === 'vue' ? import.meta.resolve(name) : new URL(`${name}.ts`, sfcUrl).href)}`)
  const { default: component } = await import(`data:text/javascript,${encodeURIComponent(`${linked}\n//# sourceURL=model-diagnostics/index.vue`)}`)
  const renderer = createRenderer({
    createComment: () => ({}), insert: () => {}, remove: () => {},
  })
  const mounted = renderer.createApp({ ...component, render: () => null }, { state }).mount({}).$.setupState
  await nextTick()
  return mounted
}

test('unsupported image models keep their capability category and are also listed in the diagnostic tab', async () => {
  const reason = '平台还不能接收这个模型需要的源视频。'
  const unsupported = { ...image, capability: 'text', advertised_modes: ['text_to_image'], support_issue: reason, upstream_spec: { supported_endpoint_types: ['openai'] } }
  const offering = { ...draft, model_id: unsupported.model_id, display_name: 'Test image', offering_id: 'offering-image', available: true, version: 1 }
  const allowed = { ...offering, model_id: 'normal-image', public_model_id: 'normal-image', offering_id: 'offering-normal', capability: 'image_generation' }
  const enabled = []
  const saved = []
  const state = reactive({
    upstreamSnapshot: { id: 'snapshot-demo', source_scope: 'primary-token' },
    upstreamCatalog: { text: [], image: [unsupported, { ...image, model_id: 'normal-image' }], video: [], other: [] },
    upstreamOfferings: [offering, allowed],
    clearMessages() {}, setUpstreamOfferingEnabled: async (...args) => enabled.push(args),
    saveUpstreamPriceDraft: async (...args) => saved.push(args),
  })
  const page = await loadModelSetup(state)
  assert.equal(page.typeLabels.unsupported, '暂不支持')
  assert.deepEqual(page.categoryCounts, { text: 0, image: 2, video: 0, other: 0, unsupported: 1 })
  page.typeFilter = 'image'
  assert.deepEqual(page.filteredRows.map(row => row.model_id), [unsupported.model_id, 'normal-image'])
  page.typeFilter = 'unsupported'
  assert.deepEqual(page.filteredRows.map(row => row.model_id), [unsupported.model_id])
  const [row] = page.filteredRows
  assert.equal(page.supportReason(row), reason)
  assert.deepEqual(page.modelModeTags(row), [{ mode: 'text_to_image', label: '文生图', configured: false }])
  assert.equal(page.editBlocker(row), reason)
  page.addModel(unsupported.model_id, 'snapshot-demo')
  assert.equal(state.alert, reason)
  assert.equal(page.priceEditor, null)
  page.search = 'not-present'
  assert.deepEqual(page.filteredRows, [])
  assert.equal(page.categoryCounts.unsupported, 1)
  assert.equal(page.enableBlocker(row, offering), reason)
  await page.enableOffering(offering)
  assert.deepEqual(enabled, [])
  await page.enableOffering(allowed)
  assert.deepEqual(enabled, [['offering-normal', true]])
  page.openEditor(page.modelRows.find(row => row.model_id === allowed.model_id), allowed)
  page.priceEditor.markupPercent = '5'
  state.upstreamCatalog.image[1].support_issue = reason
  await page.savePrice()
  assert.deepEqual(saved, [])
  assert.equal(state.alert, reason)

  const published = { ...offering, status: 'published' }
  state.upstreamOfferings = [published, allowed]
  assert.equal(page.offeringStatus(published), '已上架')
  page.openEditor(row, published)
  assert.equal(page.savedPrice.offering.offering_id, published.offering_id)
  assert.match(modelPage, /class="model-support-reason">\{\{ supportReason\(selectedRow\) \}\}/)
  assert.match(modelPage, /v-if="item.status === 'published'"[^>]*\s+ok-text="确认"[^>]*setUpstreamOfferingEnabled\(item.offering_id, false\)/)
})

test('picture filters compose with search and a catalog test uses the raw model ID without an offering', async () => {
  const models = [
    { ...image, model_id: 'text-only', advertised_modes: ['text_to_image'] },
    { ...image, model_id: 'edit-only', advertised_modes: ['image_to_image'] },
    { ...image, model_id: 'both', advertised_modes: ['text_to_image'], configured_modes: ['image_to_image'], upstream_spec: { icon: 'openai' } },
  ]
  const page = await loadModelSetup(reactive({
    upstreamCatalog: { text: [{ ...image, model_id: 'text-model', capability: 'text' }], image: models },
    upstreamOfferings: [{ ...draft, model_id: 'old-edit', public_model_id: 'old-edit-alias', display_name: 'Legacy edit', capability: 'image_edit' }],
    clearMessages() {},
  }))
  page.typeFilter = 'image'
  const ids = () => page.filteredRows.map(row => row.model_id)
  assert.deepEqual(ids(), ['text-only', 'edit-only', 'both'])
  page.imageModeFilter = 'text_to_image'
  assert.deepEqual(ids(), ['text-only', 'both'])
  page.imageModeFilter = 'image_to_image'
  assert.deepEqual(ids(), ['edit-only', 'both'])
  page.search = 'both'
  assert.deepEqual(ids(), ['both'])
  page.openImageTest(page.filteredRows[0])
  assert.deepEqual(page.testEditor, { modelId: 'both', icon: 'openai', blocker: '', preferredMode: 'image_to_image' })
  page.search = ''
  page.typeFilter = 'text'
  assert.deepEqual(ids(), ['text-model'])
  assert.equal(page.categoryCounts.image, 3)
  assert.doesNotMatch(modelPage, /新建图生图草稿|supportsNewImageEdit/)
})

test('only exact live list IDs appear, pricing-only and missing-history entries do not become models', async () => {
  const state = reactive({
    upstreamCatalog: { text: [], image: [image, { ...image, model_id: 'snapshot-only' }] },
    upstreamOfferings: [{ ...draft, model_id: 'snapshot-only', public_model_id: 'snapshot-only' }, { ...draft, model_id: image.model_id, public_model_id: 'demo-image-edit' }],
    api: { upstreamModelVisibility: async () => ({ model_ids: [image.model_id, image.model_id, 'list-only'] }) },
  })
  const page = await loadModelSetup(state)
  assert.deepEqual(page.modelRows.map(row => row.model_id), [image.model_id, 'list-only'])
  assert.doesNotMatch(modelPage, /历史配置|historicalOfferings/)
  assert.match(page.supportReason(page.modelRows[1]), /还没拿到/)
  const failed = await loadModelSetup(reactive({ upstreamCatalog: state.upstreamCatalog, api: { upstreamModelVisibility: async () => { throw Error('offline') } } }))
  assert.equal(failed.visibilityState, 'failed')
  assert.deepEqual(failed.modelRows, [])
})

test('listing status composes with type and search and ignores published historical aliases', async () => {
  const state = reactive({
    upstreamCatalog: { image: ['img-live', 'img-draft', 'img-alias-only', 'img-new'].map(model_id => ({ ...image, model_id })) },
    upstreamOfferings: [
      { ...draft, model_id: 'img-live', public_model_id: 'img-live', display_name: 'Live', status: 'published', available: false },
      { ...draft, model_id: 'img-draft', public_model_id: 'img-draft', display_name: 'Draft' },
      { ...draft, model_id: 'img-alias-only', public_model_id: 'img-legacy', display_name: 'Legacy', status: 'published' },
    ],
  })
  const page = await loadModelSetup(state)
  page.typeFilter = 'image'
  const ids = () => page.filteredRows.map(row => row.model_id)
  assert.equal(ids().length, 4)
  page.listingFilter = 'published'
  assert.deepEqual(ids(), ['img-live'])
  page.search = 'draft'
  assert.deepEqual(ids(), [])
  page.listingFilter = 'unpublished'
  assert.deepEqual(ids(), ['img-draft'])
  page.search = ''
  assert.deepEqual(ids(), ['img-draft', 'img-alias-only', 'img-new'])
  state.upstreamOfferings = null
  await nextTick()
  assert.equal(page.listingFilter, 'all')
  assert.equal(page.rowState(page.filteredRows[0]), '状态待确认')
})

test('pricing actions explain missing data and preserve access to existing prices', () => {
  const blocked = (catalog = image, publicId = image.model_id, offering, loaded = []) => priceEditBlocker(true, loaded, catalog, publicId, offering)
  assert.equal(blocked(), '')
  assert.equal(blocked(image, draft.public_model_id, draft, [draft]), '')
  assert.equal(blocked(image, draft.public_model_id, { ...draft, status: 'unpublished' }), '')
  assert.match(blocked(image, draft.public_model_id, { ...draft, status: 'published' }), /只读/)
  assert.match(blocked(image, draft.public_model_id, { ...draft, status: 'retired' }), /当前状态/)
  assert.match(priceEditBlocker(true, [], undefined, image.model_id), /已移出/)
  assert.match(priceEditBlocker(false, [], image, image.model_id), /上游目录尚未加载/)
  assert.match(blocked(image, image.model_id, undefined, null), /加载失败/)
  assert.match(blocked({ ...image, billing_unit: undefined }), /计费方式暂不支持/)
  assert.match(blocked({ ...image, channel_prices: [] }), /缺少计费维度/)
  assert.match(blocked(image, image.model_id, undefined, [draft]), /已被占用/)
  assert.match(blocked(image, '模'.repeat(54)), /模型 ID/)
})

test('token estimates require input and output in one channel but may omit unknown cache rates', () => {
  const token = { ...image, capability: 'text', billing_unit: 'token' }
  const rates = { per_1000_uncached_input: '0.004', per_1000_output: '0.012', per_1000_cache_read: '0', per_1000_cache_write: '0' }
  const partial = [{ group: 'cheap', usd_rates: { ...rates, per_1000_cache_write: undefined } }, { group: 'backup', usd_rates: { per_1000_cache_write: '0' } }]
  assert.equal(priceEditBlocker(true, [], { ...token, channel_prices: partial }, 'token'), '')
  assert.match(priceEditBlocker(true, [], { ...token, channel_prices: [{ group: 'a', usd_rates: { per_1000_uncached_input: '1' } }, { group: 'b', usd_rates: { per_1000_output: '2' } }] }, 'token'), /缺少计费维度/)
  assert.equal(priceEditBlocker(true, [], { ...token, channel_prices: [...partial, { group: 'complete', usd_rates: rates }] }, 'token'), '')
  for (const [unit, field] of [['request', 'per_request'], ['second', 'per_second'], ['image', 'per_image']]) {
    assert.equal(priceEditBlocker(true, [], { ...image, billing_unit: unit, channel_prices: [{ group: 'standard', usd_rates: { [field]: '0' } }] }, unit), '')
  }
  for (const invalid of [undefined, null, '', ' ', '-1', 'NaN', 'Infinity', '0x1', '1e2']) {
    assert.equal(channelRate({ group: 'standard', usd_rates: { per_request: invalid } }, 'per_request'), undefined)
  }
  for (const value of ['0', '12.50', '0.000001', '1'.repeat(60)]) assert.equal(validMarkup(value), true)
  for (const value of ['', '01', '.1', '1.', '-1', '1e2', '1'.repeat(61)]) assert.equal(validMarkup(value), false)
})

test('dynamic markup is editable without fabricated numerical rates', () => {
  const model = { model_id: 'dynamic-text', capability: 'text', billing_unit: 'tiered', channel_prices: [{ group: 'standard', usd_rates: {} }], upstream_spec: { billing_mode: 'tiered_expr' } }
  assert.equal(priceEditBlocker(true, [], model, model.model_id), '')
  assert.equal(priceEditBlocker(true, [draft], model, draft.public_model_id, { ...draft, pricing_rule: { unit: 'tiered' } }), '')
  assert.deepEqual(pricedChannels(model), [])
  assert.equal(lowestPricedChannel(model), undefined)
  assert.match(priceEditBlocker(true, [], { ...model, billing_unit: undefined }, model.model_id), /暂不支持/)
})

test('catalog prices hide unpriced groups and compare only real before and after rates', () => {
  const before = { billing_unit: 'request', channel_prices: [
    { group: 'default', usd_rates: {} },
    { group: 'unpriced' },
    { group: 'standard', usd_rates: { per_request: '0.4' } },
    { group: 'unchanged', usd_rates: { per_request: '0.7' } },
  ] }
  const after = { billing_unit: 'request', channel_prices: [
    { group: 'default', usd_rates: { per_request: 'NaN', per_second: '0.1' } },
    { group: 'unknown', usd_rates: { per_request: '0' } },
    { group: 'standard', usd_rates: { per_request: '0.5' } },
    { group: 'unchanged', usd_rates: { per_request: '0.70' } },
  ] }
  assert.deepEqual(pricedChannels(after).map(channel => channel.group), ['unknown', 'standard', 'unchanged'])
  assert.equal(lowestPricedChannel(after).group, 'unknown')
  assert.deepEqual(compareChannelPrices(before, after), [
    { group: 'standard', field: 'per_request', before: '0.4', after: '0.5' },
    { group: 'unknown', field: 'per_request', after: '0' },
  ])
  const highPrecision = value => ({ billing_unit: 'request', channel_prices: [{ group: 'main', usd_rates: { per_request: value } }] })
  assert.deepEqual(compareChannelPrices(highPrecision('0.500000000000000001'), highPrecision('0.500000000000000002')), [
    { group: 'main', field: 'per_request', before: '0.500000000000000001', after: '0.500000000000000002' },
  ])
  const tokenRates = { per_1000_uncached_input: '0.1', per_1000_output: '0.4', per_1000_cache_read: '0', per_1000_cache_write: '0' }
  assert.equal(lowestPricedChannel({ billing_unit: 'token', channel_prices: [
    { group: 'incomplete', usd_rates: { per_1000_uncached_input: '0' } },
    { group: 'b', usd_rates: tokenRates },
    { group: 'a', usd_rates: tokenRates },
  ] }).group, 'a')
})

test('only a saved price is needed for publication, and validation is post-publication', () => {
  assert.match(publicationBlocker(), /先保存/)
  assert.match(publicationBlocker({ status: 'retired' }), /已退役/)
  assert.equal(publicationBlocker(draft), '')
  assert.match(modelTestBlocker(draft), /上架后可测试/)
  assert.equal(publicationBlocker({ ...draft, pricing_rule: { unit: 'tiered' } }), '')
  assert.match(modelTestBlocker({ ...draft, status: 'published', available: false }), /暂不可测试/)
  assert.equal(modelTestBlocker({ ...draft, status: 'published', available: true }), '')
})

test('mock pricing lifecycle publishes without review or probe', async () => {
  const source = readFileSync(new URL('../src/api/mock.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const linked = js.replace(/from ['"]\.\/(client|types|mock-activation-export|mock-usage)(?:\.ts)?['"]/g, (_, name) => `from ${JSON.stringify(new URL(`../src/api/${name}.ts`, import.meta.url).href)}`)
  const { createMockApi } = await import(`data:text/javascript,${encodeURIComponent(linked)}`)
  const api = createMockApi('admin')
  const { changes } = await api.upstreamModelChanges()
  assert.deepEqual(changes.map(change => change.kind), ['changed', 'added'])
  assert.equal(changes[0].before_pricing.channel_prices[1].usd_rates.per_request, '0.5')
  await api.acknowledgeModelChange(changes[0].id)
  assert.deepEqual((await api.upstreamModelChanges()).changes.map(change => change.kind), ['added'])
  const video = await api.saveUpstreamPriceDraft('demo-video', {
    snapshot_id: changes[1].snapshot_id, model_id: 'demo-video', expected_version: 0,
    capability: 'video_generation', markup_percent: '0',
  })
  assert.deepEqual((await api.upstreamModelChanges()).changes, [])
  await api.setUpstreamOfferingEnabled(video.offering_id, true)
  assert.deepEqual((await api.quoteParameters('demo-video')).parameters.count, { minimum: 1, maximum: 5 })
  const videoQuote = await api.createQuote({ model_id: 'demo-video', parameters: { count: 3 } })
  assert.equal(videoQuote.quoted_points, '0.405000')
  const id = 'demo-image'
  const input = { snapshot_id: 'snapshot-demo', model_id: id, expected_version: 1, capability: 'image_generation', markup_percent: '12.50' }
  await assert.rejects(api.saveUpstreamPriceDraft('demo-image-edit', { ...input, expected_version: 0 }), /上游计费配置无效/)
  const saved = await api.saveUpstreamPriceDraft(id, input)
  assert.equal(saved.status, 'draft')
  assert.equal(saved.capability, 'image_generation')
  assert.equal(saved.upstream_reference.group, 'standard')
  assert.equal(saved.pricing_rule.per_request, '0.450000')
  await assert.rejects(api.saveUpstreamPriceDraft(id, { ...input, snapshot_id: 'outdated' }), /报价版本冲突/)
  await assert.rejects(api.saveUpstreamPriceDraft(id, input), /报价版本冲突/)
  await api.setUpstreamOfferingEnabled(saved.offering_id, true)
  const after = await api.modelPreflight(saved.offering_id)
  assert.equal(after.status, 'published')
  assert.ok(!after.listed_only)
  assert.deepEqual(after.test_ids, [])
})

test('mock supports explicit dynamic markup and publishes with no fixed quotation', async () => {
  const source = readFileSync(new URL('../src/api/mock.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const linked = js.replace(/from ['"]\.\/(client|types|mock-activation-export|mock-usage)(?:\.ts)?['"]/g, (_, name) => `from ${JSON.stringify(new URL(`../src/api/${name}.ts`, import.meta.url).href)}`)
  const { createMockApi } = await import(`data:text/javascript,${encodeURIComponent(linked)}`)
  const api = createMockApi('admin')
  const input = { snapshot_id: 'snapshot-demo', model_id: 'demo-tiered', expected_version: 0, capability: 'text', markup_percent: '12.5' }
  const saved = await api.saveUpstreamPriceDraft(input.model_id, input)
  assert.deepEqual(saved.pricing_rule, { unit: 'tiered' })
  assert.equal(saved.upstream_reference.aicost_billing.markup_percent, '12.5')
  assert.equal(saved.upstream_reference.price_multiplier, '1.125')
  const updated = await api.saveUpstreamPriceDraft(input.model_id, { ...input, expected_version: saved.version, markup_percent: '25' })
  assert.equal(updated.upstream_reference.price_multiplier, '1.25')
  const id = saved.offering_id
  await api.setUpstreamOfferingEnabled(id, true)
  assert.equal((await api.upstreamOfferings()).items.find(item => item.offering_id === id).available, true)
  const publicModel = (await api.publicModels()).items.find(item => item.id === input.model_id)
  assert.deepEqual(publicModel.price, { unit: 'tiered', rule: '按实际用量结算；暂无法提供价格预估' })
  const text = (await api.upstreamOfferings()).items.find(item => item.public_model_id === 'demo-text')
  await api.setUpstreamOfferingEnabled(text.offering_id, true)
  assert.deepEqual((await api.publicModels()).items.find(item => item.id === 'demo-text').price, {
    unit: 'token', rule: '每 100 万 Token 参考积分：未缓存输入 10，输出 20，缓存读取 5，缓存写入 10；按实际用量结算',
  })
  assert.ok((await api.models()).items.some(item => item.id === input.model_id))
  await assert.rejects(api.quoteParameters(input.model_id))
  await assert.rejects(api.createQuote({ model_id: input.model_id, parameters: {} }))
})
