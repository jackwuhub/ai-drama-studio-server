import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer, nextTick, reactive } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { channelRate, compareChannelPrices, listingPriceSummary, lowestPricedChannel, modelTestBlocker, priceEditBlocker, pricedChannels, publicationBlocker, savedMarkupComparison, validMarkup } from '../src/modules/model-diagnostics/pricing.ts'
import { modeSummary, publicModelParameters } from '../src/shared/model-catalog.ts'
import { filterPickerModels, pickerModelType, pickerRequestInterface, unlistedModels } from '../src/modules/model-diagnostics/model-picker.ts'
import { XIAOXIAO_SCOPE, xiaoxiaoPilot, xiaoxiaoPilotCapability } from '../src/modules/model-diagnostics/xiaoxiao-pilot.ts'
import { xiaoxiaoDraftParameters, xiaoxiaoProtocolChoices } from '../src/modules/model-diagnostics/xiaoxiao-catalog.ts'
import { mergeChannelMapping, xiaoxiaoMappingDefaults } from '../src/modules/model-diagnostics/channel-mapping-defaults.ts'

const publicPage = readFileSync(new URL('../src/modules/public-models/index.vue', import.meta.url), 'utf8')
const publicCard = readFileSync(new URL('../src/modules/public-models/PublicModelCard.vue', import.meta.url), 'utf8')
const keyPage = readFileSync(new URL('../src/modules/api-keys/index.vue', import.meta.url), 'utf8')
const modelPage = readFileSync(new URL('../src/modules/model-diagnostics/index.vue', import.meta.url), 'utf8')
const modelPicker = readFileSync(new URL('../src/modules/model-diagnostics/AddChannelModelModal.vue', import.meta.url), 'utf8')

test('model picker resolves classified choices without manual interface selection', () => {
  assert.doesNotMatch(modelPicker, /查看渠道参考|ChannelReferenceDialog|referenceOpen|picker-reference/)
  assert.doesNotMatch(modelPicker, /aria-label="请求接口"/)
  assert.match(modelPicker, /pickerCategoryProtocol\(pickedType\.value\)/)
  assert.match(modelPicker, /continueConfiguration/)
})
const tieredPreview = readFileSync(new URL('../src/modules/model-diagnostics/TieredPricePreview.vue', import.meta.url), 'utf8')
const operationsModal = readFileSync(new URL('../src/modules/model-diagnostics/ModelOperationsPage.vue', import.meta.url), 'utf8')
const rowActions = readFileSync(new URL('../src/modules/model-diagnostics/ModelRowActions.vue', import.meta.url), 'utf8')
const descriptionPreview = readFileSync(new URL('../src/modules/model-diagnostics/ModelDescriptionPreview.vue', import.meta.url), 'utf8')
const capabilityDetails = readFileSync(new URL('../src/modules/model-diagnostics/ModelCapabilityDetails.vue', import.meta.url), 'utf8')

test('capability drawer shows platform effective capabilities without duplicate upstream details', () => {
  assert.match(modelPage, /<ModelCapabilityDetails[\s\S]*:offering="officialOffering\(selectedRow\)"/)
  assert.match(capabilityDetails, /published_capability[\s\S]*visibleParameters/)
  assert.match(capabilityDetails, /title="平台生效能力与参数"/)
  assert.doesNotMatch(capabilityDetails, /上游参数参考|上游报价|offering\.api|xiaoxiao_catalog_details/)
  assert.doesNotMatch(modelPage, /上游声明：|平台可配置|当前公开接口/)
})

test('channel picker includes unpublished records for reconfiguration but excludes published records', () => {
  const scope = 'channel:a'
  const candidates = ['pending', 'published', 'retired', 'other-channel'].map(model_id => ({model_id, type: 'other', upstream_spec: {}}))
  const offerings = [
    { model_id: 'published', status: 'published', credential_scope: scope },
    { model_id: 'retired', status: 'retired', credential_scope: scope },
    { model_id: 'draft', status: 'draft', credential_scope: scope },
    { model_id: 'withdrawn', status: 'unpublished', credential_scope: scope },
    { model_id: 'configured', status: 'draft', configuration_version: 1, credential_scope: scope },
    { model_id: 'other-channel', status: 'published', credential_scope: 'channel:b' },
  ]
  const rows = unlistedModels(candidates, offerings, scope)
  assert.deepEqual(rows.map(row => row.model_id), ['pending', 'retired', 'other-channel', 'draft', 'withdrawn', 'configured'])
  assert.equal(rows.find(row => row.model_id === 'retired').offering, undefined, 're-add as a fresh model')
  assert.equal(rows.find(row => row.model_id === 'withdrawn').offering.status, 'unpublished')
  assert.deepEqual(unlistedModels(candidates, null, scope), [])
})

test('picker categories distinguish unknown catalog rows from already configured drafts', () => {
  const rows = unlistedModels([
    { model_id: 'photo', type: 'image', upstream_spec: {} },
    { model_id: 'pending', type: 'other', upstream_spec: {} },
    { model_id: 'chat', type: 'text', upstream_spec: {} },
  ], [{ model_id: 'old-video', display_name: 'Clip Maker', capability: 'text', request_protocol: 'openai_videos', status: 'unpublished', credential_scope: 'channel:a' },
    { model_id: 'old-picture', capability: 'image_edit', api: [{ protocol: 'gemini_generate_content' }], status: 'draft', credential_scope: 'channel:a' }], 'channel:a')
  assert.deepEqual(rows.map(pickerModelType), ['other', 'other', 'other', 'video', 'image'])
  assert.deepEqual(filterPickerModels(rows, 'other', '').map(row => row.model_id), ['photo', 'pending', 'chat'])
  assert.deepEqual(filterPickerModels(rows, 'video', ' clip ').map(row => row.model_id), ['old-video'])
  assert.deepEqual(filterPickerModels(rows, 'image', 'clip'), [])
})

test('picker maps stable protocol identifiers, not paths, names or upstream category guesses', () => {
  assert.deepEqual(['openai_chat', 'openai_responses', 'anthropic_messages', 'gemini_generate_content', 'openai_images', 'openai_image_edit', 'openai_videos']
    .map(value => pickerRequestInterface(value)?.type), ['text', 'text', 'text', 'text', 'image', 'image', 'video'])
  for (const invalid of ['', undefined, '/v1/videos', 'constructor', 'unknown']) assert.equal(pickerRequestInterface(invalid), undefined)
  assert.equal(pickerModelType({ model_id: 'KL-magi-2-1080p-2', catalog: { type: 'text' } }), 'other')
})

test('Xiaoxiao chooser does not implicitly select material-bearing or conflicting endpoints', () => {
  const catalog = advertised_protocols => ({ advertised_protocols, upstream_spec: {} })
  assert.equal(xiaoxiaoProtocolChoices(catalog(['openai_images', 'openai_image_edit']), 'image').initial, 'openai_images')
  assert.equal(xiaoxiaoProtocolChoices(catalog(['openai_image_edit']), 'image').initial, undefined)
  assert.equal(xiaoxiaoProtocolChoices(catalog(['openai_image_edit']), 'image', 'openai_image_edit').initial, 'openai_image_edit')
  assert.equal(xiaoxiaoProtocolChoices(catalog(['openai_chat', 'openai_responses']), 'text').initial, undefined)
  assert.equal(xiaoxiaoProtocolChoices(catalog(['openai_videos']), 'image').initial, 'openai_images')
})

test('a sole exact catalog endpoint outranks synthesized family protocol hints', () => {
  const catalog = { advertised_protocols: ['openai_chat', 'anthropic_messages'], upstream_spec: {
    parameter_evidence: { version: 1, endpoints: [{ method: 'POST', path: '/v1/messages' }] },
  } }
  const picked = xiaoxiaoProtocolChoices(catalog, 'text')
  assert.equal(picked.initial, 'anthropic_messages')
  assert.equal(picked.options[0].value, 'anthropic_messages')
  assert.doesNotMatch(picked.options.find(option => option.value === 'openai_chat').label, /目录|建议/)
  assert.equal(xiaoxiaoProtocolChoices(catalog, 'text', 'openai_chat').initial, 'openai_chat', 'preserve a saved choice')
})

test('Xiaoxiao image draft unions pixel suggestions without enabling codec, delivery format or multiple outputs', () => {
  const endpoints = [{ method:'POST', path:'/v1/images/generations' }, { method:'POST', path:'/v1/images/edits' }]
  const parameter_evidence = { version:1, endpoints, parameters:[
    { name:'size', type:'enum', options:['1024x1024', '1024x1536'], examples:['1024x1024', '1536x1024', '2048x2048', '2K'], default:'2K' },
    { name:'quality', type:'enum', options:['standard', 'medium', 'high', 'auto'], default:'auto', required:true },
    { name:'response_format', type:'enum', options:['url', 'b64_json'] },
    { name:'n', type:'integer', minimum:1, maximum:4 },
    { name:'output_format', type:'enum', options:['jpeg', 'png'] },
  ], media:[{ kind:'image', role:'edit', max_count:5 }] }
  const catalog = { upstream_spec:{ parameter_evidence } }
  const expected = [
    { name:'size', type:'enum', required:false, options:['1024x1024', '1024x1536', '1536x1024', '2048x2048'] },
    { name:'quality', type:'enum', required:false, options:['standard', 'medium', 'high', 'auto'] },
  ]
  assert.deepEqual(xiaoxiaoDraftParameters(catalog, 'openai_images'), expected)
  assert.deepEqual(xiaoxiaoDraftParameters(catalog, 'openai_image_edit'), expected)
  const reparsed = { upstream_spec:{ parameter_evidence:{ ...parameter_evidence, version:2, draft_excluded_fields:['size'],
    description_evidence:[{ kind:'restriction', source:'description.规格参数', text:'固定 1K。' }] } } }
  assert.deepEqual(xiaoxiaoDraftParameters(reparsed, 'openai_images'), expected, 'older evidence must also retain editable size suggestions')
  assert.deepEqual(xiaoxiaoDraftParameters({ upstream_spec:{ parameter_evidence:{ ...parameter_evidence, version:2 } } }, 'openai_images'), expected)
  assert.deepEqual(xiaoxiaoDraftParameters(catalog, 'openai_videos'), [])
  endpoints.push({ method:'POST', path:'/v1/videos' })
  assert.deepEqual(xiaoxiaoDraftParameters(catalog, 'openai_images'), [])
})

test('empty public catalog still allows creating a Key for all models', () => {
  assert.match(publicPage, /publicModelsLoaded[^>]*当前暂无上架模型/)
  assert.match(keyPage, /modelCatalogLoaded && !state\.models\.length[^>]*当前暂无上架模型，仍可创建授权全部模型的 Key/)
  assert.match(keyPage, /可用模型未加载成功。/)
})

test('model table has two listing tabs and keeps category, search and media filters', () => {
  assert.match(modelPage, /<a-tabs v-model:active-key="listingTab"[\s\S]*key="published"[\s\S]*key="unpublished"/)
  assert.match(modelPage, /@toggle-listing="publishOffering\(record\)"/)
  assert.match(modelPage, /@remove="draftToRemove = record"/)
  assert.match(rowActions, /<TableAction v-if="removable"[^>]*text="移除"[^>]*tone="danger"[^>]*@click="emit\('remove'\)"/)
  assert.doesNotMatch(rowActions, /<a-dropdown|更多操作/)
  assert.match(modelPage, /title="移除模型记录"[\s\S]*?@ok="draftToRemove && removeDraft\(draftToRemove\)"/)
  assert.match(modelPage, /<a-popover v-if="publicationBlocker\(record\)"[\s\S]*?查看原因/)
  assert.match(modelPage, /<div v-if="listingTab === 'published'" class="model-filters"[^>]*>\s*<a-radio-group v-model:value="typeFilter" aria-label="模型类别"/)
  const filters = modelPage.match(/<div v-if="listingTab === 'published'" class="model-filters"[^>]*>[\s\S]*?<\/div>/)?.[0] ?? ''
  const controls = filters.match(/<a-(?:radio-group|input)\b[^>]*>/g) ?? []
  assert.equal(controls.length, 4)
  assert.ok(controls.every(control => control.includes(':size="filterSize"')))
  assert.match(modelPage, /\{\{ typeLabels\[type\] \}\} \(\{\{ formatBusinessNumber\(categoryCounts\[type\]\) \}\}\)/)
  assert.doesNotMatch(modelPage, /<a-radio-group[^>]+aria-label="上架状态"/)
  assert.match(modelPage, /key="model"[^>]*fixed="left"/)
  assert.match(modelPage, /key="actions" title="操作" fixed="right" :width="196"/)
  assert.equal((modelPage.match(/title="操作" fixed="right" :width="136"/g) ?? []).length, 2)
  assert.match(modelPage, /@container catalog-card[\s\S]*--catalog-model-width: clamp\(/)
  assert.match(modelPage, /class="model-table model-listing-table"[^>]+:scroll="\{ x: 913 \}"/)
  assert.doesNotMatch(modelPage, /channel-rates-scroll|\.description-body\s*\{[^}]*overflow/)
})

test('operator rows keep one status pill and move protocol details into the drawer', () => {
  const modelColumn = modelPage.match(/<a-table-column key="model"[^>]*fixed="left"[\s\S]*?<\/a-table-column>/)?.[0] ?? ''
  const actionsColumn = modelPage.match(/<a-table-column key="offerings"[\s\S]*?<\/a-table-column>/)?.[0] ?? ''
  assert.equal((modelColumn.match(/<a-tag/g) ?? []).length, 1)
  assert.doesNotMatch(modelColumn, /configured_api|advertised_protocols|v-for/)
  assert.match(modelColumn, /<TableAction label="查看能力" tone="view" @click="detailId = record.model_id"/)
  assert.match(modelPage, /key="channel-model"[\s\S]*?<TableAction label="查看能力" tone="view" @click="detailOfferingId = record.offering_id"/)
  assert.doesNotMatch(rowActions, /查看能力/)
  assert.match(modelPage, /title="模型能力详情"[\s\S]*<ModelCapabilityDetails/)
  assert.doesNotMatch(actionsColumn, /configurableTextWires|配置.*Responses|配置.*Gemini/)
  assert.equal((actionsColumn.match(/@configure="openOperations\(record\)"/g) ?? []).length, 1)
  assert.doesNotMatch(actionsColumn, /open(Test|ImageTest|CapabilityEditor)|测试记录/)
  assert.equal((operationsModal.match(/<a-modal\b/g) ?? []).length, 0)
  assert.match(operationsModal, /id="model-capabilities"[\s\S]*<CapabilityTemplateModal[^>]+:snapshot-id="snapshotId \|\| newModel\?\.snapshotId"/)
  assert.match(operationsModal, /id="model-description"[\s\S]*v-model:value="publicDescriptionInput"/)
  assert.match(operationsModal, /<OperatorModelTestModal[\s\S]*:editing-template="testTemplate"/)
  assert.doesNotMatch(operationsModal, /编辑预览|PublicModelCard|tab="连通性测试"|保存说明/)
  assert.doesNotMatch(modelPage, /@readiness-changed/)
  assert.match(operationsModal, /:save-configuration="newModel \? undefined : saveConfiguration"[^>]+@saved="configurationSaved"/)
  const operationsBlock = modelPage.match(/<ModelOperationsPage v-if="operationsEditor"[\s\S]*?<\/ModelOperationsPage>/)?.[0]
  assert.ok(operationsBlock)
  assert.doesNotMatch(operationsBlock, /editManualMarkup|publishOffering|修改加价|>上架</)
  assert.doesNotMatch(operationsModal, /priceVersionId|price-version-id/)
  assert.match(rowActions, /!published && publicationBlocker[^>]*label="上架"[^>]*disabled/)
  assert.match(operationsModal, /id="model-description"[\s\S]*id="model-capabilities"[\s\S]*id="model-pricing"/)
  assert.doesNotMatch(operationsModal, /id="model-integration"/)
  assert.doesNotMatch(actionsColumn, /\{\{ item\.public_model_id \}\}|offeringStatus\(|executionGroup\(/)
})

test('channel model status and capability actions sit below the model name', () => {
  const channelColumn = modelPage.match(/<a-table-column key="channel-model"[\s\S]*?<\/a-table-column>/)?.[0] ?? ''
  assert.doesNotMatch(channelColumn.split(">")[0], /width=/)
  assert.match(channelColumn, /model-identity[\s\S]*model-row-actions[\s\S]*查看能力/)
  assert.match(modelPage, /\.aligned-summary \{ display:grid; grid-template-columns:minmax\(0, 1fr\)/)
})

test('model lists keep pricing inside the unified editor instead of the action column', () => {
  assert.equal((modelPage.match(/<ModelRowActions\b/g) ?? []).length, 3)
  assert.doesNotMatch(modelPage + rowActions, /openSavedPrice|售价查看\/修改/)
  assert.match(rowActions, /configurationOnly \? '配置' : '配置 \/ 测试'[\s\S]*published \? '下架' : '上架'[\s\S]*label="移除模型"/)
  assert.match(rowActions, /\.model-row-actions \{[^}]*flex-wrap: wrap/)
  assert.doesNotMatch(modelPage, /manualPriceEditor|priceEditor|saveUpstreamPriceDraft/)
  assert.match(operationsModal, /id="model-pricing"[\s\S]*v-model:value="markupInput"/)
  assert.match(operationsModal, /expected_revision: configuration\.revision, expected_status: configuration\.status/)
})

test('listing prices put units above amounts and markups below upstream amounts', () => {
  const listing = readFileSync(new URL('../src/modules/model-diagnostics/ModelListingPrice.vue', import.meta.url), 'utf8')
  assert.match(listing, /<span[^>]*>{{ price\.unitLabel }}<\/span>\s*<span v-if="price\.range">{{ price\.range }}<\/span>/)
  const reference = readFileSync(new URL('../src/modules/model-diagnostics/ModelReferencePrice.vue', import.meta.url), 'utf8')
  assert.match(reference, /<span[^>]*>{{ summary\.unitLabel\.replace[^}]*}}<\/span>\s*<span v-if="summary\.range">{{ summary\.range }}<\/span>[\s\S]*加价 {{ formatBusinessPercent/)
  assert.doesNotMatch(listing, /<details\b|未缓存|缓存读取/)
})

test('user model detail is read-only and never requests quotes or submits jobs', () => {
  assert.match(publicPage, /title="模型详情"/)
  assert.match(publicPage, /<ModelPrice :price="selectedModel.price"/)
  assert.match(publicPage, /state\.api\.publicModel\(id, request.signal\)/)
  assert.match(publicPage, /selectedModel\.value = undefined[\s\S]*await props\.state\.api\.publicModel/)
  assert.match(publicPage, /if \(request\.signal\.aborted\) return[\s\S]*selectedModel\.value = model/)
  assert.doesNotMatch(publicPage, /api\.(?:quoteParameters|startGeneration|submit)|<a-form|获取报价|提示词|提交生成|公开参数名/)
  assert.match(publicPage, /<ModelGuide[^>]+:model="selectedModel"/)
  assert.equal(modeSummary(['text_to_image', 'image_to_image', 'text_to_image', 'unknown']), '文生图、图生图')
  assert.deepEqual(publicModelParameters({ count: { minimum: 5, maximum: 30 }, stream: true, quality: { values: ['auto', 'internal'] }, internal_cost: 2 }, text => text === 'internal' ? '' : text), [
    { key: 'stream', label: '流式响应', value: '支持', required:false, defaultValue:'' },
    { key: 'count', label: '时长（秒）', value: '5–30', required:false, defaultValue:'' },
    { key: 'quality', label: '质量', value: 'auto', required:false, defaultValue:'' },
  ])
})

const image = {
  model_id: 'demo-image', capability: 'image_generation', billing_unit: 'request', upstream_spec: {},
  channel_prices: [{ group: 'standard', usd_rates: { per_request: '0.4' } }],
}
const draft = { public_model_id: 'demo-image', status: 'draft', pricing_rule: { unit: 'request', per_request: '0.4' } }
const testedPrice = { price_version_id: 'price-v1', price_ready: true, connectivity_status: 'passed', can_publish: true }

test('listing reads saved platform rules without a quote or a markup preview', () => {
  const offering = { ...draft, group: 'g', aicost_billing: { markup_percent: '25', points_per_usd: '1' } }
  const price = listingPriceSummary(offering)
  assert.deepEqual(price, { unitLabel: '积分 / 次', note: '', rates: [{ label: '参考价', points: '0.4' }] })
  const tiered = { ...offering, pricing_rule: { unit: 'tiered' } }
  assert.deepEqual(listingPriceSummary(tiered), { unitLabel: '', note: '按实际用量结算；暂无法提供价格预估', rates: [] })
  assert.equal(listingPriceSummary({ ...offering, pricing_rule: undefined }).note, '暂无平台售价')
})

async function loadModelSetup(state) {
  // Tests can override the live list to exercise pricing-only and historical
  // entries independently from the list returned by AiCost.
  state.upstreamSnapshot ??= { id: 'snapshot-demo', source_scope: 'primary-token' }
  state.api ??= { upstreamModelVisibility: async () => ({ model_ids: Object.values(state.upstreamCatalog ?? {}).flat().map(model => model.model_id) }) }
  state.clearMessages ??= function () { this.alert = '' }
  return loadSetup('index.vue', modelPage, { state })
}

test('catalog price changes format read-only values without losing access to the exact comparison', async () => {
  const page = await loadModelSetup({ upstreamOfferings: [] })
  assert.equal(page.displayComparedPrice('0.000000000012345'), '¥0.000000000012345')
  assert.equal(page.displayComparedPrice(undefined), '—')
  assert.equal(page.displayCatalogValue('group_model_prices', { main: '12345.678', backup: '0' }), 'main：1.23万、backup：0')
  assert.equal(page.rawCatalogValue({ main: '12345.678', backup: '0' }), '{"main":"12345.678","backup":"0"}')
  assert.equal(page.displayCatalogValue('billing_expr', 'p*12000'), 'p*12000')
  assert.match(modelPage, /:title="rate\.before">\{\{ displayComparedPrice\(rate\.before\) \}\}/)
})

test('Xiaoxiao snapshot cannot feed the legacy AICost model table or primary visibility request', async () => {
  const notices = { changes: [{ id: 'legacy-change', kind: 'added' }], sync_notices: [{ id: 'legacy-notice', source_scope: 'primary-token' }] }
  const state = reactive({ upstreamOfferings: [], upstreamHasPrimary: true, upstreamConfiguredExits: ['xiaoxiao'], upstreamChanges: notices,
    upstreamSnapshot: { id: 'snapshot-x', source_scope: XIAOXIAO_SCOPE }, upstreamCatalog: { image: [{ model_id: 'gpt-image-2.6' }] },
    api: { upstreamModelVisibility: async () => assert.fail('No primary visibility with Xiaoxiao selected') } })
  const page = await loadModelSetup(state)
  assert.equal(page.showUpdates, false)
  assert.equal(page.unreadCatalogNoticeCount, 0)
  state.upstreamChanges.sync_notices.push({ id: 'xiaoxiao-notice', source_scope: XIAOXIAO_SCOPE })
  assert.equal(page.showUpdates, true)
  assert.deepEqual(page.pendingSyncNotices.map(notice => notice.id), ['xiaoxiao-notice'])
  state.upstreamChanges.changes.push({ id: 'xiaoxiao-change', source_scope: XIAOXIAO_SCOPE, kind: 'changed', model_id: 'h3', fields: [] })
  assert.deepEqual(page.pendingChanges.map(change => change.id), ['xiaoxiao-change'])
  assert.equal(page.unreadCatalogNoticeCount, 2)
  assert.equal(page.changeRows[0].source, '笑笑')
  state.upstreamChanges.changes.push({ id: 'xiaoxiao-removed', source_scope: XIAOXIAO_SCOPE, kind: 'removed', model_id: 'gone', fields: [] })
  assert.deepEqual(page.pendingChanges.map(change => change.id), ['xiaoxiao-change', 'xiaoxiao-removed'])
  assert.equal(page.changeLabel(page.pendingChanges[1]), '上游目录移除')
  assert.doesNotMatch(modelPage, /state\.syncUpstream\('xiaoxiao'\)/)
})

async function loadSetup(filename, source, props, listeners = {}) {
  const sfcUrl = new URL(`../src/modules/model-diagnostics/${filename}`, import.meta.url)
  const { descriptor } = parse(source, { filename })
  const script = compileScript(descriptor, { id: filename }).content
  const js = ts.transpileModule(script, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const linked = js.replace(/^import (\w+) from ['"]\.\.?\/[^'"]+\.vue['"];?$/gm, 'const $1 = {};')
    .replace(/from ['"](vue|\.\.?\/[^'"]+)['"]/g, (_, name) => `from ${JSON.stringify(name === 'vue' ? import.meta.resolve(name) : new URL(name.endsWith('.ts') ? name : `${name}.ts`, sfcUrl).href)}`)
  const { default: component } = await import(`data:text/javascript,${encodeURIComponent(`${linked}\n//# sourceURL=model-diagnostics/${filename}`)}`)
  const renderer = createRenderer({
    createComment: () => ({}), insert: () => {}, remove: () => {},
  })
  const mounted = renderer.createApp({ ...component, render: () => null }, { ...props, ...listeners }).mount({}).$.setupState
  await nextTick()
  return mounted
}

test('picker never falls back to a retired channel when Xiaoxiao is unavailable', async () => {
  const state = reactive({ upstreamOfferings: [], explain: ({ message }) => message, api: {
    upstreamChannels: async () => ({ items: [{ id: 'aicost', adapter: 'aicost', credential_scope: 'primary-token' }] }),
    upstreamModels: async () => assert.fail('Retired channel must not load the catalog'),
  } })
  const picker = await loadSetup('AddChannelModelModal.vue', modelPicker, { state })
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(picker.error, '')
  assert.deepEqual(picker.rows, [])
  assert.equal(picker.ready, false)
})

test('AICost first save keeps exact channel and operator configuration without upstream prefill', async () => {
  const channel = { id: 'aicost', adapter: 'aicost', name: 'AICost', credential_scope: 'channel:aicost', configured: true }
  const sameModel = { model_id: 'same-name', offering_id: 'xiaoxiao-offering', credential_scope: XIAOXIAO_SCOPE, status: 'published' }
  const calls = []
  const state = reactive({ upstreamOfferings: [sameModel], explain: ({ message }) => message, api: {
    upstreamChannels: async () => ({ items: [channel] }),
    aicostCandidates: async () => ({ source_scope: channel.credential_scope, publishable: false, candidates: [
      { model_id: 'same-name', kind: 'video', endpoint_labels: ['openai_chat'] },
      { model_id: 'unknown', kind: 'unknown' },
    ] }),
    upstreamModelIDs: async () => assert.fail('AICost must not load Xiaoxiao’s catalog'),
    modelConfiguration: async () => assert.fail('AICost must not read an existing configuration by ID'),
    createModelConfiguration: async (...args) => { calls.push(args); return { status: 'unpublished', channel_scope: channel.credential_scope } },
  } })
  const emitted = []
  const picker = await loadSetup('AddChannelModelModal.vue', modelPicker, { state }, { onConfigure: selection => emitted.push(selection) })
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(picker.counts.other, 1)
  picker.search = 'manual-id'
  assert.deepEqual(picker.matches, [])
  picker.search = ''
  picker.selected = 'unknown'
  assert.equal(picker.ready, false)
  picker.continueConfiguration()
  assert.deepEqual(emitted, [])
  picker.selected = 'same-name'
  assert.equal(picker.pickedPublished, undefined)
  assert.equal(picker.ready, true)
  picker.continueConfiguration()
  const [newModel] = emitted
  assert.deepEqual(newModel, { channel, modelId: 'same-name', modelType: 'video', requestProtocol: 'openai_videos' })
  const modal = await loadSetup('ModelOperationsPage.vue', operationsModal, { state, modelId: newModel.modelId, modelType: newModel.modelType, blocker: '', newModel })
  assert.equal(modal.saveBlocked, true)
  assert.deepEqual(calls, [])
  modal.prepareTest()
  assert.equal(modal.testTemplate, undefined)
  const template = { schema_version: 1, model_id: '', capabilities: [xiaoxiaoPilotCapability(xiaoxiaoPilot('h3-video'))] }
  await assert.rejects(modal.createConfiguration(template), /检查新模型/)
  modal.priceDraft = { unit: 'second', per_second: '0.5' }
  modal.markupInput = '15'
  assert.deepEqual(JSON.parse(modal.mappingText), { version: 1 })
  modal.mappingText = '[]'
  assert.equal(modal.saveBlocked, true)
  assert.match(modal.footerMessage, /渠道映射/)
  const mapping = { version: 1, request_fields: { seconds: 'duration' }, submit_fields: { id: '/data/id' } }
  modal.mappingText = JSON.stringify(mapping)
  await modal.createConfiguration(template)
  assert.equal(calls.length, 1)
  assert.equal(calls[0][1], 'aicost')
  assert.equal(calls[0][0].channel_scope, 'channel:aicost')
  assert.equal(calls[0][0].request_protocol, 'openai_videos')
  assert.equal(calls[0][0].snapshot_id, undefined)
  assert.equal(calls[0][0].markup_percent, '15')
  assert.equal(calls[0][0].price_mode, 'platform_manual')
  assert.deepEqual(calls[0][0].template.channel_mapping, mapping)
  assert.deepEqual(calls[0][0].template.capabilities, template.capabilities)
  assert.deepEqual(calls[0][0].pricing_rule, { unit: 'second', per_second: '0.5' })
  const savedAICost = { ...sameModel, offering_id: 'aicost-offering', credential_scope: channel.credential_scope }
  state.upstreamOfferings.push(savedAICost)
  picker.selected = 'same-name'
  picker.continueConfiguration()
  assert.deepEqual(emitted[1], savedAICost)
  assert.equal(calls.length, 1)
})

test('AICost scoped edit rejects a mismatched reply and keeps pricing separate from mapping-only saves', async () => {
  const scope = 'channel:aicost', id = 'aicost-offer'
  const offering = { offering_id: id, model_id: 'same-name', credential_scope: scope, status: 'published' }
  const mapping = { version: 1, request_fields: { model: 'model_name' } }
  const configuration = { offering_id: id, upstream_model_id: offering.model_id, channel_scope: scope,
    status: 'published', revision: 1, config_token: 'aicost-token', request_protocol: 'openai_videos',
    pricing_rule: { unit: 'second', per_second: '0.55' }, reference_rule: { unit: 'second', per_second: '0.5' }, markup_percent: '10', public_description: '说明',
    template: { schema_version: 1, model_id: id, capabilities: [], platform_owned: true, channel_mapping: mapping } }
  const calls = []
  let actualScope = XIAOXIAO_SCOPE
  const api = {
    upstreamChannels: async () => ({ items: [] }),
    modelConfiguration: async (...args) => { calls.push(args); return { ...configuration, channel_scope: actualScope } },
    saveModelConfiguration: async (id, body, scope) => {
      calls.push([id, body, scope])
      return { ...configuration, revision: 2, template: body.template }
    },
  }
  const modal = await loadSetup('ModelOperationsPage.vue', operationsModal, {
    state: { api }, modelId: id, modelType: 'video', blocker: '', offering,
  })
  await assert.rejects(modal.loadConfiguration(), /无法确认/)
  assert.equal(modal.canEdit, false)
  actualScope = scope
  await modal.loadConfiguration()
  assert.deepEqual(calls, [[id, scope], [id, scope]])
  assert.deepEqual(JSON.parse(modal.mappingText), mapping)
  assert.deepEqual(modal.priceDraft, configuration.reference_rule)
  assert.equal(modal.markupInput, '10')
  const newMapping = { version: 1, submit_fields: { request_id: '/meta/id' } }
  modal.mappingText = JSON.stringify(newMapping)
  await modal.saveConfiguration(configuration.template)
  assert.equal(calls[2][0], id)
  assert.equal(calls[2][2], scope)
  assert.equal(calls[2][1].expected_config_token, 'aicost-token')
  assert.equal(calls[2][1].expected_status, 'published')
  assert.equal(calls[2][1].price_mode, undefined)
  assert.deepEqual(calls[2][1].template.channel_mapping, newMapping)
})

test('Xiaoxiao configuration saves platform rates and statement markup without catalog prices', async () => {
  const channel = { id: 'xiaoxiao', adapter: 'xiaoxiao', name: '笑笑', credential_scope: XIAOXIAO_SCOPE }
  const modelId = 'h3-video', pilot = xiaoxiaoPilot(modelId)
  const calls = []
  const api = { createModelConfiguration: async (body, channel) => { calls.push([body, channel]); return { status: 'unpublished' } } }
  const newModel = { modelId, modelType: pilot.modelType, requestProtocol: pilot.protocol, channel, snapshotId: 'snapshot-x' }
  const modal = await loadSetup('ModelOperationsPage.vue', operationsModal, { state: { api }, modelId, modelType: pilot.modelType, blocker: '', newModel })
  await new Promise(resolve => setImmediate(resolve))
  const template = { schema_version: 1, model_id: '', capabilities: [xiaoxiaoPilotCapability(pilot)] }
  const pricingRule = { unit: 'second', per_second: '0.5' }
  modal.priceDraft = pricingRule
  modal.markupInput = '1e-3'
  await assert.rejects(modal.createConfiguration(template))
  modal.markupInput = ' 10 '
  await modal.createConfiguration(template)
  assert.equal(calls[0][0].price_mode, 'follow')
  assert.deepEqual(calls[0][0].pricing_rule, pricingRule)
  assert.equal(calls[0][0].markup_percent, '10')
})

test('Xiaoxiao pricing PUT retains revision and edits on conflict without a catalog sequence', async () => {
  const modelId = 'h3-video', offeringId = 'offer-x', pilot = xiaoxiaoPilot(modelId)
  const template = { schema_version: 1, model_id: offeringId, capabilities: [xiaoxiaoPilotCapability(pilot)] }
  const original = { offering_id: offeringId, upstream_model_id: modelId, status: 'published', revision: 3, config_token: 'v3', template,
    public_description: '原说明', markup_percent: '10', reference_rule: { unit: 'second', per_second: '1' }, supports_markup_edit: true, pricing_rule: { unit: 'second', per_second: '0.1' },
    xiaoxiao_price_policy: { mode: 'follow', markup_percent: '10', status: 'applied' } }
  const calls = []
  const api = { upstreamChannels: async () => ({ items: [] }), modelConfiguration: async () => original,
    saveModelConfiguration: async (id, body) => {
      calls.push([id, JSON.parse(JSON.stringify(body))])
      if (calls.length === 1) throw new Error('配置已变化')
      return { ...original, revision: 4, config_token: 'v4', public_description: '新说明',
        xiaoxiao_price_policy: { ...original.xiaoxiao_price_policy, markup_percent: '20' } }
    },
  }
  const modal = await loadSetup('ModelOperationsPage.vue', operationsModal, { state: { api }, modelId: offeringId, modelType: 'video', blocker: '', offering: { model_id: modelId, offering_id: offeringId, credential_scope: XIAOXIAO_SCOPE } })
  await modal.loadConfiguration()
  assert.equal(modal.markupInput, '10')
  modal.markupInput = ''
  assert.equal(modal.saveBlocked, true)
  modal.markupInput = '20'
  modal.publicDescriptionInput = '新说明'
  await assert.rejects(modal.saveConfiguration(template), /配置已变化/)
  assert.equal(modal.markupInput, '20')
  await modal.saveConfiguration(template)
  assert.equal(calls[1][1].markup_percent, '20')
  assert.equal(calls[1][1].expected_config_token, 'v3')
  assert.equal(calls[1][1].expected_catalog_sequence, undefined)
  assert.deepEqual(calls[0], calls[1])
})

test('model settings show the display name and resolve the bound channel by scope', async () => {
  const mount = (offering, api = {}) => loadSetup('ModelOperationsPage.vue', operationsModal, {
    state: { api }, modelId: 'platform-id', modelType: 'text', blocker: '', offering,
  })
  const offering = { display_name: '示例模型', model_id: 'upstream-id', credential_scope: 'channel:custom' }
  const custom = await mount(offering, { upstreamChannels: async () => ({ items: [{ credential_scope: 'channel:custom', name: '自定义渠道' }] }) })
  assert.equal(custom.modelName, '示例模型')
  assert.equal(custom.channelName, '自定义渠道')
  assert.equal((await mount(offering)).channelName, 'custom')
  assert.equal((await mount({ ...offering, credential_scope: 'primary-token' })).channelName, '历史渠道（已停用）')
  assert.equal((await mount(undefined)).channelName, '未绑定')
  assert.match(operationsModal, /<strong>\{\{ modelName \}\}<\/strong>[\s\S]*渠道：\{\{ channelName \}\}/)
})

test('unified editor submits capability, markup and copy in one PUT and advances the revision only on success', async () => {
  const calls = []
  const modelId = 'platform-id'
  const template = { schema_version: 1, model_id: modelId, capabilities: [] }
  const config = { public_model_id: modelId, offering_id: 'offering', status: 'draft', revision: 0, legacy_price_version_id: 'legacy-pin',
    model_type: 'text', template, public_description: '旧说明', markup_percent: '5', reference_rule: { unit: 'token', per_1000000_input: '1', per_1000000_output: '2' }, supports_markup_edit: true }
  const api = {
    modelConfiguration: async model => { calls.push(['GET', model]); return config },
    saveModelConfiguration: async (model, body) => {
      calls.push(['PUT', model, JSON.parse(JSON.stringify(body))])
      if (calls.length === 2) throw new Error('配置已变化')
      return { ...config, revision: calls.length - 2, legacy_price_version_id: undefined, markup_percent: '15', public_description: '新说明' }
    },
  }
  const modal = await loadSetup('ModelOperationsPage.vue', operationsModal, { state: { api }, modelId, modelType: 'text', blocker: '', initialTab: 'price' })
  assert.equal(modal.canEdit, false)
  await modal.loadConfiguration()
  assert.equal(modal.markupInput, '5')
  modal.markupInput = ' -5 '
  assert.equal(modal.saveBlocked, true)
  await assert.rejects(modal.saveConfiguration(template))
  assert.equal(calls.length, 1)
  modal.markupInput = ' 15 '
  modal.publicDescriptionInput = ' 新说明 '
  await assert.rejects(modal.saveConfiguration(template), { message: '配置已变化' })
  assert.equal(modal.markupInput, ' 15 ')
  assert.equal(modal.publicDescriptionInput, ' 新说明 ')
  const ownedTemplate = { ...template, platform_owned: true, channel_mapping: { version: 1 } }
  const payload = { expected_revision: 0, expected_status: 'draft', legacy_price_version_id: 'legacy-pin', template: ownedTemplate, price_mode: 'follow', pricing_rule: config.reference_rule, markup_percent: '15', public_description: '新说明' }
  assert.deepEqual(calls[1], ['PUT', config.offering_id, payload])
  const saved = await modal.saveConfiguration(template)
  assert.deepEqual(calls[2], ['PUT', config.offering_id, payload])
  modal.configurationSaved(saved.status, saved.public_description)
  await modal.saveConfiguration(template)
  assert.deepEqual(calls[3], ['PUT', config.offering_id, { expected_revision: 1, expected_status: 'draft', template: ownedTemplate }])
})

test('the picker hands off only the selected request protocol; markup belongs to the configuration editor', async () => {
  const calls = []
  const template = { schema_version: 1, model_id: '', capabilities: [] }
  for (const requestProtocol of ['openai_chat', 'openai_responses']) {
    const newModel = { modelId: 'upstream-id', modelType: 'text', snapshotId: 'snapshot', channel: { id: 'custom', name: '自定义渠道' }, requestProtocol }
    const api = { createModelConfiguration: async (...args) => { calls.push(args); return { public_model_id: 'mdl-new' } } }
    const modal = await loadSetup('ModelOperationsPage.vue', operationsModal, { state: { api }, modelId: newModel.modelId, modelType: 'text', blocker: '', newModel })
    assert.equal(modal.channelName, '自定义渠道')
    assert.equal(modal.markupInput, '0')
    assert.equal(modal.testBlocker, '请先检查当前配置并启用至少一项能力。')
    modal.editor = { canTest: true, currentTestTemplate: () => template }
    assert.equal(modal.testBlocker, '')
    modal.prepareTest()
    assert.deepEqual(modal.testTemplate, { ...template, model_id: newModel.modelId })
    modal.markupInput = ' 15 '
    modal.fixedRule = { unit: 'token', per_1000000_input: '1', per_1000000_output: '2' }
    modal.publicDescriptionInput = ' 用户侧描述 '
    assert.deepEqual(calls, [])
    assert.deepEqual(await modal.createConfiguration(template), { public_model_id: 'mdl-new' })
    assert.deepEqual(calls.pop(), [{ model_id: 'upstream-id', request_protocol: requestProtocol, snapshot_id: 'snapshot', price_mode: 'follow', pricing_rule: { unit: 'token', per_1000000_input: '1', per_1000000_output: '2' }, markup_percent: '15', template: { ...template, platform_owned: true, channel_mapping: { version: 1 } }, public_description: '用户侧描述' }, 'custom'])
    assert.equal(Object.hasOwn(newModel, 'price'), false)
  }
})

test('operator edits platform copy independently of channel reference', async () => {
  const { createMockApi } = await import('./fixtures/mock.ts')
  const api = createMockApi('admin')
  api.setToken('mock-admin')
  const { items } = await api.upstreamOfferings()
  const item = items.find(row => row.public_model_id === 'demo-text')
  // Seed the synthetic demo fixture; all operator edits below use the unified API.
  const fixture = await api.capabilityDraft(item.public_model_id)
  if (!fixture.version) await api.saveCapabilityDraft(item.public_model_id, 0, fixture.template)
  if (item.status !== 'published') await api.setUpstreamOfferingEnabled(item.offering_id, true)
  const state = reactive({ api, modelImportsDisabled: true, upstreamOfferings: (await api.upstreamOfferings()).items,
    async refreshUpstreamOfferings() { this.upstreamOfferings = (await api.upstreamOfferings()).items },
    explain: error => error.message,
  })
  const page = await loadModelSetup(state)
  const current = state.upstreamOfferings.find(row => row.offering_id === item.offering_id)
  current.upstream_description = '渠道保存的原始说明'
  page.openChannelOperations(current)
  assert.equal(page.operationsUpstreamDescription, '渠道保存的原始说明')
  const openEditor = () => loadSetup('ModelOperationsPage.vue', operationsModal, {
    state, modelId: item.public_model_id, modelType: 'text', blocker: '', offering: page.operationsOffering,
  }, { onPublicDescriptionSaved: page.publicDescriptionSaved })
  const description = '适合长文摘要。\n也可以解释代码。'
  let modal = await openEditor()
  const currentConfig = await modal.loadConfiguration()
  modal.publicDescriptionInput = ` ${description} `
  const save = async () => {
    const saved = await modal.saveConfiguration(currentConfig.template)
    modal.configurationSaved(saved.status, saved.public_description)
  }
  await save()
  assert.equal(modal.savedDescription, description)
  assert.equal(page.operationsOffering.public_description, description)
  assert.equal((await api.publicModels()).items.find(model => model.id === item.public_model_id).description, description)
  assert.equal((await api.publicModel(item.public_model_id)).description, description)
  modal = await openEditor()
  await modal.loadConfiguration()
  assert.equal(modal.publicDescriptionInput, description)
  modal.publicDescriptionInput = ''
  await save()
  assert.equal((await api.publicModel(item.public_model_id)).description, undefined)
  assert.equal(state.upstreamOfferings.find(row => row.offering_id === item.offering_id).status, 'published')
  assert.doesNotMatch(modelPage, /编辑公开说明|添加公开说明/)
  assert.match(operationsModal, /平台下游说明[\s\S]*<a-textarea/)
  assert.doesNotMatch(operationsModal, /<XiaoxiaoIntegrationDetails|上游说明（只读）/)
  assert.doesNotMatch(modelPage, /<ChannelReferenceDialog|label="渠道参考"/)
  assert.match(publicCard, /props\.model\.description/)
  assert.match(publicPage, /publicDescription\(selectedModel\.description, 4096\)/)
})

test('saved markup comparisons use the pinned billing source without fabricating prices', () => {
  for (const [points_per_usd, saved] of [['1', '0.600000'], ['7.2', '4.320000']]) {
    const item = { ...draft, price_multiplier: '1',
      aicost_billing: { markup_percent: '50', points_per_usd }, pricing_rule: { unit: 'request', per_request: saved } }
    const [rate] = savedMarkupComparison(item, '25').rates
    assert.equal(rate.current, saved)
    assert.ok(Math.abs(rate.upstream - 0.4) < 1e-12)
    assert.ok(Math.abs(rate.estimated - 0.5) < 1e-12)
    assert.equal(savedMarkupComparison(item, 'bad').rates[0].estimated, undefined)
  }
  const item = { ...draft, model_id: 'same-upstream-id', price_multiplier: '1',
    aicost_billing: { markup_percent: '50', points_per_usd: '1' },
    pricing_rule: { unit: 'token', per_1000_uncached_input: '0.75', per_1000_output: '1.50', per_1000_cache_read: '0' },
  }
  assert.deepEqual(savedMarkupComparison(item, '100').rates, [
    { field: 'per_1000_uncached_input', upstream: 0.5, current: '0.75', estimated: 1 },
    { field: 'per_1000_output', upstream: 1, current: '1.50', estimated: 2 },
    { field: 'per_1000_cache_read', upstream: 0, current: '0', estimated: 0 },
    { field: 'per_1000_cache_write', upstream: undefined, current: undefined, estimated: undefined },
  ])
  for (const dynamic of [{ ledger_only: true }, { pricing_rule: { unit: 'tiered' } }, { model_id: '火山-超分-720p' }]) {
    assert.deepEqual(savedMarkupComparison({ ...item, ...dynamic }, '100'), { actualLedgerOnly: true, rates: [] })
  }
  for (const aicost_billing of [undefined, { points_per_usd: '0', markup_percent: '50' },
    { points_per_usd: '1', channel_markups: { estimate: '50' } }]) {
    assert.deepEqual(savedMarkupComparison({ ...item, aicost_billing }, '100').rates[0],
      { field: 'per_1000_uncached_input', upstream: undefined, current: '0.75', estimated: undefined })
  }
})

test('configuration opens the exact stored offering without a catalog or a write', async () => {
  const items = ['primary-token', 'channel:extra'].map((credential_scope, i) => ({ ...draft,
    offering_id: `offering-${i}`, model_id: 'same-upstream-id', public_model_id: `model-${i}`, credential_scope,
    status: i === 0 ? 'published' : 'unpublished', source_snapshot_id: `frozen-${i}`, manual_source: i === 1,
  }))
  const state = reactive({ modelImportsDisabled: true, upstreamOfferings: items, upstreamCatalog: null })
  const page = await loadModelSetup(state)
  for (const item of items) {
    page.openChannelOperations(item)
    assert.equal(page.operationsEditor.initialTab, 'configuration')
    assert.equal(page.operationsEditor.modelId, item.offering_id)
    assert.equal(page.operationsOffering.offering_id, item.offering_id)
    assert.equal(page.operationsEditor.snapshotId, undefined)
  }
})

test('configured drafts and withdrawn models can be removed by offering ID even if refresh is stale', async () => {
  const item = { ...draft, offering_id: 'draft-id', configuration_version: 1, status: 'draft' }
  const withdrawn = { ...item, offering_id: 'withdrawn-id', status: 'unpublished' }
  const calls = []
  const state = reactive({ upstreamOfferings: [item, withdrawn], clearMessages() {}, explain: err => err.message,
    refreshUpstreamOfferings: async () => {},
    api: { upstreamModelVisibility: async () => ({ model_ids: [] }), removeUpstreamDraft: async id => { calls.push(id) } },
  })
  const page = await loadModelSetup(state)
  assert.equal(page.pendingRows.length, 2)
  await page.removeDraft({ ...item, status: 'published' })
  assert.deepEqual(calls, [])
  await page.removeDraft(withdrawn)
  await page.removeDraft(item)
  assert.deepEqual(calls, ['withdrawn-id', 'draft-id'])
  assert.deepEqual(page.pendingRows, [])
})

test('111 priced but unconfigured rows stay out of pending; only saving configuration adds a row', async () => {
  const item = { ...draft, offering_id: 'new-draft', public_model_id: 'new-model', model_id: 'new-model', display_name: 'New model', capability: 'image_generation', status: 'draft', price_ready: true }
  const existing = Array.from({ length: 111 }, (_, i) => ({ ...item, offering_id: `catalog-${i}`, public_model_id: `catalog-${i}`, model_id: `catalog-${i}`, status: i % 2 ? 'draft' : 'unpublished' }))
  let refreshes = 0
  const state = reactive({ upstreamOfferings: [...existing, item],
    refreshUpstreamOfferings: async () => { refreshes++ },
    async setUpstreamOfferingEnabled() { state.upstreamOfferings = [{ ...item, status: 'published', available: true }]; return true },
  })
  const page = await loadModelSetup(state)
  assert.deepEqual(page.pendingRows, [])
  page.configureAddedModel(item)
  assert.equal(page.listingTab, 'published')
  assert.deepEqual(page.pendingRows, [])
  await page.configurationSaved('draft')
  assert.equal(page.listingTab, 'unpublished')
  assert.equal(page.savedConfiguration, 'new-draft')
  assert.equal(refreshes, 1)
  page.operationsEditor = null
  assert.deepEqual(page.pendingRows.map(row => row.offering_id), ['new-draft'])
  assert.deepEqual(page.filteredRows, [])
  state.upstreamOfferings = [{ ...item, current_configuration_revision: 1 }]
  assert.equal(page.pendingRows.length, 1)
  page.openChannelOperations(page.pendingRows[0])
  page.search = 'old search'
  await page.publishOffering(item)
  assert.equal(page.listingTab, 'published')
  assert.equal(page.operationsEditor, null)
  assert.deepEqual(page.pendingRows, [])
  assert.deepEqual(page.filteredRows.map(row => row.model_id), ['new-model'])
})

test('saving a published model refreshes its contract while leaving it listed and the editor open', async () => {
  const item = { ...draft, offering_id:'existing', public_model_id:'existing', model_id:'existing', capability:'text', status:'published', available:true, configuration_version:1 }
  let refreshes = 0
  const state = reactive({ upstreamOfferings:[item],
    refreshUpstreamOfferings: async () => { refreshes++; state.upstreamOfferings = [{ ...item, configuration_version:2 }] },
    setUpstreamOfferingEnabled: async () => { assert.fail('live save must not change listing state') },
  })
  const page = await loadModelSetup(state)
  page.openChannelOperations(item)
  await page.configurationSaved('published')
  assert.equal(refreshes, 1)
  assert.equal(page.listingTab, 'published')
  assert.equal(page.savedConfigurationStatus, 'published')
  assert.equal(page.operationsEditor.modelId, 'existing')
  assert.equal(page.operationsOffering.configuration_version, 2)
  assert.deepEqual(page.pendingRows, [])
})

test('a published model without an optional template moves to pending after withdrawal and refresh', async () => {
  const item = { ...draft, offering_id: 'formerly-live', model_id: 'existing', public_model_id: 'existing', status: 'published', configuration_version: 0, price_ready: true, previously_published: true }
  const legacy = { ...item, offering_id: 'legacy', model_id: 'legacy', status: 'unpublished', previously_published: false }
  const state = reactive({ upstreamOfferings: [item, legacy],
    async setUpstreamOfferingEnabled(id, enabled) {
      assert.equal(id, item.offering_id)
      assert.equal(enabled, false)
      state.upstreamOfferings = [{ ...item, status: 'unpublished' }, legacy]
      return true
    },
  })
  const page = await loadModelSetup(state)
  assert.deepEqual(page.pendingRows, [])
  await page.unpublishOffering(item)
  assert.equal(page.listingTab, 'unpublished')
  assert.deepEqual(page.pendingRows.map(row => row.offering_id), ['formerly-live'])
  const reloaded = await loadModelSetup(state)
  assert.deepEqual(reloaded.pendingRows.map(row => row.offering_id), ['formerly-live'])
})

test('the shared dialog pins the saved offering and reacts to current listing readiness', async () => {
  const state = reactive({
    upstreamSnapshot:{ id:'historical', source_scope:'primary-token' },
    upstreamCatalog:{ image:[image] },
    upstreamOfferings:[{ ...draft, ...testedPrice, model_id:image.model_id, public_model_id:image.model_id, offering_id:'image-offering', source_snapshot_id:'newer-offering', status:'published' }],
    clearMessages() {},
  })
  const setup = await loadModelSetup(state)
  setup.openOperations(setup.modelRows.find(row => row.model_id === image.model_id))
  assert.deepEqual(setup.operationsEditor, { modelId:'image-offering', modelType:'image', initialTab:'configuration', preferredMode:'text_to_image' })
  assert.equal(setup.operationsOffering.connectivity_status, 'passed')
  state.upstreamOfferings[0].connectivity_status = 'stale'
  assert.equal(setup.operationsOffering.connectivity_status, 'stale')
  state.upstreamSnapshot = { id:'newly-loaded', source_scope:'primary-token' }
  await nextTick()
  assert.equal(setup.operationsEditor.snapshotId, undefined)
  state.upstreamCatalog = null
  setup.openOperations({ model_id:'text-model', type:'text', offerings:[{ ...draft, offering_id:'text-offering', model_id:'text-model', public_model_id:'text-model', capability:'text' }] })
  assert.deepEqual(setup.operationsEditor, { modelId:'text-offering', modelType:'text', initialTab:'configuration' })
})

test('catalog warnings do not override listing readiness from current configuration', async () => {
  const reason = '平台还不能接收这个模型需要的源视频。'
  const unsupported = { ...image, support_issue: reason }
  const item = { ...draft, model_id: image.model_id, ...testedPrice, price_version_id: undefined, current_configuration_revision: 1 }
  const enabled = []
  const state = reactive({ upstreamCatalog: { image: [unsupported] }, upstreamOfferings: [item],
    async setUpstreamOfferingEnabled(id, value) { enabled.push([id, value]); return true },
  })
  const page = await loadModelSetup(state)
  assert.deepEqual(page.pendingRows.map(row => row.offering_id), [item.offering_id])
  assert.equal(publicationBlocker(page.pendingRows[0]), '')
  await page.publishOffering(page.pendingRows[0])
  assert.deepEqual(enabled, [[item.offering_id, true]])
  assert.match(publicationBlocker({ ...item, can_publish: false }), /尚未确认/)
  assert.equal(publicationBlocker({ ...item, price_ready: false, pricing_rule: undefined }), '')
  assert.doesNotMatch(modelPage, /调用异常|未接通：/)
})

test('published Xiaoxiao and AICost offerings share table filters without combining same-name models', async () => {
  const page = await loadModelSetup(reactive({ upstreamOfferings: [
    { ...draft, offering_id: 'text-id', credential_scope: 'channel:xiaoxiao', model_id: 'claude-haiku', display_name: 'Claude', call_name: 'haiku-app', status: 'published', capability: 'text' },
    { ...draft, offering_id: 'aicost-id', credential_scope: 'channel:aicost', model_id: 'claude-haiku', display_name: 'Claude AICost', call_name: 'haiku-alt', status: 'published', capability: 'text' },
    { ...draft, offering_id: 'image-id', credential_scope: 'channel:xiaoxiao', model_id: 'picture', status: 'published', capability: 'image_generation', available: true, published_capability: { modes: ['text_to_image'] } },
    { ...draft, offering_id: 'draft-id', credential_scope: 'channel:xiaoxiao', status: 'draft', capability: 'text' },
  ] }))
  const ids = () => page.filteredChannelOfferings.map(item => item.offering_id)
  assert.equal(page.xiaoxiaoMode, true)
  assert.equal(page.publishedCount, 3)
  assert.deepEqual(page.categoryCounts, { text: 2, image: 1, video: 0, other: 0 })
  assert.deepEqual(ids(), ['text-id', 'aicost-id'])
  page.search = 'HAIKU-APP'
  assert.deepEqual(ids(), ['text-id'])
  page.search = 'missing'
  assert.deepEqual(ids(), [])
  page.search = ''
  page.typeFilter = 'image'
  assert.deepEqual(ids(), ['image-id'])
  page.imageModeFilter = 'image_to_image'
  assert.deepEqual(ids(), [])
  assert.deepEqual(page.filteredPrimaryRows, [])
})

test('AICost publish and withdraw target only the saved scoped offer without a connectivity verdict', async () => {
  const scope = 'channel:aicost'
  const aicost = { ...draft, model_id: 'same-name', display_name: 'Same Name', offering_id: 'aicost-id', credential_scope: scope,
    status: 'unpublished', capability: 'text', current_configuration_revision: 1, price_ready: true, can_publish: true,
    connectivity_status: 'untested', available: false }
  const xiaoxiao = { ...aicost, offering_id: 'xiaoxiao-id', credential_scope: XIAOXIAO_SCOPE, status: 'published' }
  const calls = []
  const state = reactive({ upstreamOfferings: [xiaoxiao, aicost],
    async setUpstreamOfferingEnabled(id, enabled, scope) {
      calls.push([id, enabled, scope])
      state.upstreamOfferings.find(row => row.offering_id === id).status = enabled ? 'published' : 'unpublished'
      return true
    },
  })
  const page = await loadModelSetup(state)
  assert.equal(publicationBlocker(aicost), '')
  assert.deepEqual(page.pendingRows.map(item => item.offering_id), [aicost.offering_id])
  await page.publishOffering(aicost)
  assert.deepEqual(page.filteredChannelOfferings.map(item => item.offering_id), [xiaoxiao.offering_id, aicost.offering_id])
  await page.unpublishOffering(aicost)
  assert.equal(page.listingTab, 'unpublished')
  assert.equal(xiaoxiao.status, 'published')
  assert.deepEqual(calls, [[aicost.offering_id, true, scope], [aicost.offering_id, false, scope]])
})

test('published picture filters compose with search', async () => {
  const models = [
    { ...image, model_id: 'text-only', advertised_modes: ['text_to_image'] },
    { ...image, model_id: 'edit-only', advertised_modes: ['image_to_image'] },
    { ...image, model_id: 'both', advertised_modes: ['text_to_image'], configured_modes: ['image_to_image'], upstream_spec: { icon: 'openai' } },
  ]
  const page = await loadModelSetup(reactive({
    upstreamCatalog: { text: [{ ...image, model_id: 'text-model', capability: 'text' }], image: models },
    upstreamOfferings: [...models, { ...image, model_id: 'text-model', capability: 'text' }].map(model => ({ ...draft, ...model, offering_id: `offering:${model.model_id}`, display_name: model.model_id, public_model_id: model.model_id, status: 'published', available: true, published_capability: { modes: [...(model.advertised_modes ?? []), ...(model.configured_modes ?? [])] } })),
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
  page.openOperations(page.filteredRows[0])
  assert.deepEqual(page.operationsEditor, { modelId: 'offering:both', modelType:'image', initialTab:'configuration', preferredMode: 'image_to_image' })
  assert.equal(page.operationsOffering.public_model_id, 'both')
  page.search = ''
  page.typeFilter = 'text'
  assert.deepEqual(ids(), ['text-model'])
  assert.equal(page.categoryCounts.image, 3)
  assert.doesNotMatch(modelPage, /新建图生图草稿|supportsNewImageEdit/)
})

test('video mode filters compose with publication and search, and upscale is source video only', async () => {
  const video = { ...image, capability: 'video_generation' }
  const route = (mode, media_inputs = {}) => ({ endpoint: '/v1/videos', mode, media_inputs })
  const models = [
    { ...video, model_id: 'prompt-only', configured_modes: ['text_to_video'] },
    { ...video, model_id: 'image-reference', advertised_modes: ['image_to_video'] },
    { ...video, model_id: 'source-reference', configured_api: [route('adapted', { videos: 3 })] },
    { ...video, model_id: 'upscale', configured_modes: ['video_upscale'], configured_api: [route('video_upscale', { videos: 1 })] },
    { ...video, model_id: 'unconfirmed' },
  ]
  const page = await loadModelSetup(reactive({
    upstreamCatalog: { video: models },
    upstreamOfferings: [{ ...draft, model_id: 'upscale', public_model_id: 'upscale', display_name: 'Upscale', capability: 'video_generation', status: 'published', available: true, api: [route('video_upscale', { videos: 1 })] }],
  }))
  page.typeFilter = 'video'
  const ids = () => page.filteredRows.map(row => row.model_id)
  assert.deepEqual(ids(), ['upscale'])
  page.videoModeFilter = 'text_to_video'
  assert.deepEqual(ids(), [])
  page.videoModeFilter = 'image_to_video'
  assert.deepEqual(ids(), [])
  page.videoModeFilter = 'video_to_video'
  assert.deepEqual(ids(), ['upscale'])
  assert.equal(page.rowModeSummary(page.filteredRows[0]), '已公开：视频超分')
  page.search = 'source'
  assert.deepEqual(ids(), [])
  assert.match(modelPage, /aria-label="视频模式"[\s\S]*文生视频[\s\S]*图生视频[\s\S]*视频生视频/)
})

test('published video filters use saved modes even when the upstream catalog disagrees', async () => {
  const offering = (id, modes) => ({ ...draft, model_id: id, public_model_id: id, capability: 'video_generation', status: 'published', available: true,
    api: [{ endpoint: '/v1/videos', mode: 'adapted' }], published_capability: { modes } })
  const page = await loadModelSetup(reactive({
    upstreamCatalog: { video: [
      { ...image, capability: 'video_generation', model_id: 'saved-image', advertised_modes: ['text_to_video'] },
      { ...image, capability: 'video_generation', model_id: 'catalog-only-image', advertised_modes: ['image_to_video'] },
    ] },
    upstreamOfferings: [offering('saved-image', ['text_to_video', 'image_to_video']), offering('catalog-only-image', ['text_to_video'])],
  }))
  page.typeFilter = 'video'
  page.videoModeFilter = 'image_to_video'
  assert.deepEqual(page.filteredRows.map(row => row.model_id), ['saved-image'])
  assert.match(page.rowModeSummary(page.filteredRows[0]), /已公开：文生视频.*图生视频/)
})

test('operations only lists saved offerings even when the upstream directory has other IDs', async () => {
  const page = await loadModelSetup(reactive({
    upstreamCatalog: { image: [{ ...image, model_id: 'snapshot-only' }] },
    upstreamOfferings: [{ ...draft, model_id: image.model_id, public_model_id: image.model_id, status: 'published' }],
    api: { upstreamModelVisibility: async () => assert.fail('model operations must not request live visibility') },
  }))
  assert.deepEqual(page.modelRows.map(row => row.model_id), [image.model_id])
  assert.doesNotMatch(modelPage, /upstreamModelVisibility|modelMetadata/)
})

test('published tab shows published models; drafts remain available in the other tab', async () => {
  const state = reactive({
    upstreamCatalog: { image: ['img-live', 'img-draft', 'img-alias-only', 'img-new'].map(model_id => ({ ...image, model_id })) },
    upstreamOfferings: [
      { ...draft, model_id: 'img-live', public_model_id: 'img-live', display_name: 'Live', status: 'published', available: false },
      { ...draft, model_id: 'img-draft', public_model_id: 'img-draft', display_name: 'Draft', configuration_version: 1 },
      { ...draft, model_id: 'img-alias-only', public_model_id: 'img-legacy', display_name: 'Legacy', status: 'published' },
    ],
  })
  const page = await loadModelSetup(state)
  page.typeFilter = 'image'
  const ids = () => page.filteredRows.map(row => row.model_id)
  assert.deepEqual(ids(), ['img-live'])
  assert.equal(page.categoryCounts.image, 1)
  assert.deepEqual(page.pendingRows.map(row => row.model_id), ['img-draft'])
  page.search = 'draft'
  assert.deepEqual(ids(), [])
  page.search = ''
  assert.deepEqual(ids(), ['img-live'])
  state.upstreamOfferings = null
  await nextTick()
  assert.deepEqual(ids(), [])
  assert.deepEqual(page.modelRows, [])
})

test('pricing actions explain missing data and preserve access to existing prices', () => {
  const blocked = (catalog = image, publicId = image.model_id, offering, loaded = []) => priceEditBlocker(true, loaded, catalog, publicId, offering)
  assert.equal(blocked(), '')
  assert.equal(blocked(image, draft.public_model_id, draft, [draft]), '')
  assert.equal(blocked(image, draft.public_model_id, { ...draft, status: 'unpublished' }), '')
  assert.match(blocked(image, draft.public_model_id, { ...draft, status: 'published' }), /售价查看\/修改/)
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

test('publication requires saved pricing and server readiness, not a test verdict', () => {
  assert.match(publicationBlocker(), /先保存/)
  assert.match(publicationBlocker({ status: 'retired' }), /已退役/)
  assert.match(publicationBlocker(draft), /重新保存/)
  for (const connectivity_status of ['untested', 'pending', 'failed', 'stale', 'passed']) {
    assert.equal(publicationBlocker({ ...draft, ...testedPrice, connectivity_status }), '')
  }
  assert.match(publicationBlocker({ ...draft, ...testedPrice, can_publish: false }), /尚未确认/)
  assert.equal(publicationBlocker({ ...draft, ...testedPrice, pricing_rule: { unit: 'tiered' } }), '')
  assert.equal(modelTestBlocker(draft), '')
  assert.equal(modelTestBlocker(), '')
  assert.match(modelTestBlocker({ ...draft, status: 'retired' }), /不能发起/)
  assert.equal(modelTestBlocker({ ...draft, status: 'published', available: true }), '')
})

test('mock accepts execution evidence from before pricing was saved and never publishes automatically', async () => {
  const { createMockApi } = await import('./fixtures/mock.ts')
  const api = createMockApi('admin')
  api.setToken('mock-admin')
  const { changes } = await api.upstreamModelChanges()
  assert.deepEqual(changes.map(change => change.kind), ['changed', 'added'])
  assert.equal(changes[0].before_pricing.channel_prices[1].usd_rates.per_request, '0.5')
  await api.acknowledgeModelChange(changes[0].id)
  assert.deepEqual((await api.upstreamModelChanges()).changes.map(change => change.kind), ['added'])
  assert.ok(!(await api.upstreamOfferings()).items.some(item => item.model_id === 'demo-video'))
  await api.startOperatorModelTest({ model_id: 'demo-video', mode: 'video_generation', template_version: 1, parameters: { prompt: 'Video test' } }, {}, 'video-pass')
  const video = await api.saveUpstreamPriceDraft('demo-video', {
    snapshot_id: changes[1].snapshot_id, model_id: 'demo-video', expected_version: 0,
    capability: 'video_generation', markup_percent: '0',
  })
  assert.deepEqual((await api.upstreamModelChanges()).changes, [])
  assert.ok(!(await api.publicModels()).items.some(item => item.id === 'demo-video'))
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
  await api.startOperatorModelTest({ model_id: id, mode: 'image_generation', template_version: 1, parameters: { prompt: 'Image test' } }, {}, 'image-pass')
  await api.setUpstreamOfferingEnabled(saved.offering_id, true)
  const after = await api.modelPreflight(saved.offering_id)
  assert.equal(after.status, 'published')
  assert.ok(!after.listed_only)
  assert.deepEqual(after.test_ids, [])
  const before = await api.publicModel(id)
  const edit = { ...input, expected_version: saved.version, markup_percent: '50', reuse_price_source: true, apply_to_published: true }
  const live = await api.saveUpstreamPriceDraft(id, edit)
  assert.equal(live.status, 'published')
  assert.equal(live.pricing_rule.per_request, '0.600000')
  assert.notEqual(live.price_version_id, saved.price_version_id)
  assert.deepEqual((await api.publicModel(id)).parameters, before.parameters)
  assert.match((await api.publicModel(id)).price.rule, /0\.6/)
  await assert.rejects(api.saveUpstreamPriceDraft(id, edit), { status: 409 })
})

test('mock live save changes the public capability without unlisting or changing pricing', async () => {
  const { createMockApi } = await import('./fixtures/mock.ts')
  const api = createMockApi('admin')
  api.setToken('mock-admin')
  const id = 'demo-text'
  const initial = await api.capabilityDraft(id)
  const draft = await api.saveCapabilityDraft(id, initial.version, initial.template, 'draft')
  assert.equal(draft.status, 'draft')
  await assert.rejects(api.publicModel(id), { status:404 })
  const offering = (await api.upstreamOfferings()).items.find(item => item.public_model_id === id)
  await api.setUpstreamOfferingEnabled(offering.offering_id, true)
  assert.equal((await api.capabilityDraft(id)).status, 'draft') // Legacy GET shape; listing state comes from offerings.
  const template = structuredClone(draft.template)
  template.capabilities[0].parameters.push({ name:'max_output_tokens', label:'最大输出 Token 数', type:'integer', required:false, default:128 })
  await assert.rejects(api.saveCapabilityDraft(id, draft.version, template, 'draft'), { status:409 })
  await assert.rejects(api.saveCapabilityDraft(id, draft.version, { ...template, capabilities:[] }, 'published'), { status:422 })
  assert.equal((await api.publicModel(id)).parameters.max_output_tokens, undefined)
  const updated = await api.saveCapabilityDraft(id, draft.version, template, 'published')
  assert.equal(updated.status, 'published')
  const live = (await api.upstreamOfferings()).items.find(item => item.public_model_id === id)
  assert.equal(live.configuration_version, updated.version)
  assert.equal(live.status, 'published')
  assert.equal(live.price_version_id, offering.price_version_id)
  assert.deepEqual(live.pricing_rule, offering.pricing_rule)
  assert.equal((await api.publicModel(id)).parameters.max_output_tokens.default, 128)
})

test('mock keeps diagnostics independent of markup and publishes tiered pricing without a fixed quotation', async () => {
  const { createMockApi } = await import('./fixtures/mock.ts')
  const api = createMockApi('admin')
  api.setToken('mock-admin')
  const input = { snapshot_id: 'snapshot-demo', model_id: 'demo-tiered', expected_version: 0, capability: 'text', markup_percent: '12.5' }
  const saved = await api.addChannelModel(input, 'aicost')
  assert.match(saved.public_model_id, /^mdl-[0-9a-f]{32}$/)
  assert.equal(saved.model_id, input.model_id)
  assert.deepEqual(saved.pricing_rule, { unit: 'tiered' })
  assert.equal(saved.upstream_reference.aicost_billing.markup_percent, '12.5')
  assert.equal(saved.upstream_reference.price_multiplier, '1.125')
  const tieredTest = { model_id: saved.public_model_id, mode: 'text_chat', template_version: 1, parameters: { prompt: 'Tiered test' } }
  await api.startOperatorModelTest(tieredTest, {}, 'first-tiered')
  const updated = await api.saveUpstreamPriceDraft(saved.public_model_id, { ...input, expected_version: saved.version, markup_percent: '25' })
  assert.equal(updated.upstream_reference.price_multiplier, '1.25')
  assert.notEqual(updated.price_version_id, saved.price_version_id)
  const id = saved.offering_id
  assert.equal((await api.upstreamOfferings()).items.find(item => item.offering_id === id).connectivity_status, 'untested')
  await api.setUpstreamOfferingEnabled(id, true)
  assert.equal((await api.upstreamOfferings()).items.find(item => item.offering_id === id).available, true)
  const publicModel = (await api.publicModels()).items.find(item => item.id === saved.public_model_id)
  assert.deepEqual(publicModel.price, { unit: 'tiered', rule: '按实际用量结算；暂无法提供价格预估' })
  const text = (await api.upstreamOfferings()).items.find(item => item.public_model_id === 'demo-text')
  await api.startOperatorModelTest({ model_id: text.model_id, mode: 'text_chat', template_version: 1, parameters: { prompt: 'Text test' } }, {}, 'text-pass')
  await api.setUpstreamOfferingEnabled(text.offering_id, true)
  assert.deepEqual((await api.publicModels()).items.find(item => item.id === 'demo-text').price, {
    unit: 'token', rule: '每 100 万 Token 参考积分：未缓存输入 10，输出 20，缓存读取 5，缓存写入 10；按实际用量结算',
  })
  assert.ok((await api.models()).items.some(item => item.id === saved.public_model_id))
  assert.ok(!(await api.models()).items.some(item => item.id === input.model_id))
  await assert.rejects(api.quoteParameters(input.model_id))
  await assert.rejects(api.createQuote({ model_id: input.model_id, parameters: {} }))
})

test('embedded capability editor leaves save feedback to the operations footer', () => {
  const editor = readFileSync(new URL('../src/modules/model-diagnostics/CapabilityTemplateModal.vue', import.meta.url), 'utf8')
  assert.match(editor, /<footer v-if="!embedded" class="editor-footer">/)
  assert.match(operationsModal, /editor\.value\?\.success/)
})
