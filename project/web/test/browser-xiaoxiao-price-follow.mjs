// PLAYWRIGHT_MODULE=/absolute/path/to/playwright CHROME_BIN=/absolute/path/to/chromium node test/browser-xiaoxiao-price-follow.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h, ref } from 'vue'
import Antd, { ConfigProvider, theme } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import { ApiError } from '/src/api/client.ts'
 import Panel from '/src/modules/model-diagnostics/ModelOperationsPage.vue'
 import Picker from '/src/modules/model-diagnostics/AddChannelModelModal.vue'
 import { observeWorkspaceDataMotion } from '/src/layouts/workspace-data-motion.ts'
import PublicPrice from '/src/modules/public-models/ModelPrice.vue'
const channel = { id:'xiaoxiao', name:'笑笑', adapter:'xiaoxiao', credential_scope:'channel:xiaoxiao' }
const modelId = 'h3-video'
const flexId = 'h3-video-flex'
const omniId = 'Gemini Omni 1.2 Flash'
const omniCatalog = { model_id:omniId, upstream_spec:{ xiaoxiao_video_contract:{ model:omniId, billing_unit:'second',
  resolutions:{ '360p':{minimum:3, maximum:15}, '720p':{minimum:3, maximum:15}, '1080p':{minimum:3, maximum:11} },
  aspect_ratios:['16:9','9:16'], default_seconds:5, default_resolution:'720p', prompt_max_runes:25000 },
  parameter_evidence:{ version:2, endpoints:[{method:'POST',path:'/v1/videos'}], media:[{kind:'image',role:'reference',max_count:4}] } } }
const publicationBlock = '当前视频规格的结算费率尚未就绪。'
const longPublicationBlock = publicationBlock.repeat(8)
const genericId = 'catalog-only-84'
const textId = 'glm-5.3-flash'
const haikuId = 'claude-haiku-4-5-20251001'
const opusId = 'claude-opus-5-5'
const opusCost = { unit:'token', per_1000000_input:'0.416', per_1000000_output:'2.08' }
const solId = 'gpt-6.2-sol'
const solRawPrice = '输入¥0.169/M · 输出¥0.845/M · 缓存读¥0.00845/M | long_context: 输入¥0.338/M · 输出¥1.2675/M · 缓存读¥0.0169/M'
const solBase = { unit:'token', per_1000000_input:'0.169', per_1000000_output:'0.845' }
const solRates = [ ['base', '≤272K', ['0.169', '0.845', '0.00845']], ['long_context', '>272K', ['0.338', '1.2675', '0.0169']] ]
  .flatMap(([tier, threshold, rates]) => rates.map((rate, i) => ({ tier, threshold, rate, dimension:['input','output','cache_read'][i], unit:'per_1m_tokens' })))
const solCatalog = { model_id:solId, upstream_spec:{ parameter_evidence:{ version:2,
  endpoints:[{ method:'POST', path:'/v1/chat/completions' }],
  parameters:[{ name:'temperature', type:'number', minimum:0, maximum:2 }, { name:'max_tokens', type:'integer' }, { name:'top_p', type:'number', minimum:0, maximum:1 }],
  description_evidence:[{ kind:'capability', source:'description.核心能力', text:'支持图文多模态、流式输出、工具调用与 0.5 折缓存读取。' }],
} } }
const missingTextId = 'text-without-output-tariff'
const complexId = 'catalog-only-complex'
const textCost = { unit:'token', per_1000000_input:'0.000003', per_1000000_output:'0.012345' }
const cost = { unit:'second', per_second:'0.67' }
const flexRates = [
  { resolution:'480p', per_second:'0.0308' }, { resolution:'720p', per_second:'0.0493' },
  { resolution:'768p', per_second:'0.0555' }, { resolution:'960p', per_second:'0.0925' },
  { resolution:'1080p', per_second:'0.1048' },
]
const flexCatalog = { model_id:flexId, upstream_spec:{ parameter_evidence:{ version:2,
  endpoints:[{ method:'POST', path:'/v1/videos' }], media:[{ kind:'image', role:'reference', max_count:9 },
    { kind:'video', role:'reference', max_count:3 }, { kind:'audio', role:'reference', max_count:3 }],
} } }
const prompt = { name:'prompt', label:'提示词', type:'text', required:true }
const video = { id:'video_generation', adapter:'aicost_video', label:'视频生成', parameters:[prompt], inputs:[], rules:[] }
const flexVideo = { ...video, inputs:['image_urls','style_references'].map((name, i) => ({ name, label:name,
  required:false, max_count:i + 2, max_bytes:1024, mime_types:['image/png'] })) }
const published = { offering_id:'published-gpt', model_id:'gpt-image-2.6', status:'published', capability:'image_generation', credential_scope:channel.credential_scope }
const flexDraft = { offering_id:'draft-flex', model_id:flexId, status:'unpublished', capability:'video_generation', credential_scope:channel.credential_scope,
  can_publish:false, price_ready:false, publication_issue:longPublicationBlock }
const legacyDraft = { offering_id:'draft-legacy', model_id:modelId, status:'unpublished', capability:'video_generation', credential_scope:channel.credential_scope }
const textDraft = { offering_id:'draft-text', model_id:textId, status:'unpublished', capability:'text', credential_scope:channel.credential_scope }
const opusDraft = { offering_id:'draft-opus', model_id:opusId, status:'unpublished', capability:'text', credential_scope:channel.credential_scope }
const solDraft = { offering_id:'draft-sol', model_id:solId, status:'unpublished', capability:'text', credential_scope:channel.credential_scope }
const image = { id:'image_generation', adapter:'openai_image', label:'图片生成', parameters:[prompt], inputs:[], rules:[] }
const text = { id:'text_chat', adapter:'openai_chat', label:'文本生成', parameters:[prompt], inputs:[], rules:[] }
const photoId = 'gpt-image-2'
const photo = { model_id:photoId, upstream_spec:{ endpoint:'/v1/images/generations · /v1/images/edits', parameter_evidence:{
  version:1, endpoints:[{ method:'POST', path:'/v1/images/generations' }, { method:'POST', path:'/v1/images/edits' }],
  parameters:[{ name:'size', type:'enum', examples:['1024x1024', '1536x1024', '2048x2048', '2K'] }, { name:'quality', type:'enum', options:['standard', 'medium', 'high', 'auto'], default:'auto', required:true }, { name:'n', type:'integer', minimum:1, maximum:4 }, { name:'response_format', type:'enum', options:['url', 'b64_json'] }],
  media:[{ kind:'image', role:'edit' }],
} } }
const generic = { model_id:genericId, upstream_spec:{
  description:'目录说明：' + '长内容适配'.repeat(40), endpoint:'POST /v1/videos', parameters:'duration_seconds=2–7, 参考图片可选',
  parameter_evidence:{ version:1, endpoints:[{ method:'POST', path:'/v1/videos' }], parameters:[{ name:'duration_seconds', type:'integer', minimum:2, maximum:7, default:5, required:true, sources:['description'] }, { name:'resolution', type:'enum', examples:['1080p'] }, { name:'audio', type:'boolean', default:true }], media:[{ kind:'image', max_count:3 }] },
} }
const dark = new URL(location.href).searchParams.get('appearance') === 'dark'
document.documentElement.setAttribute('data-workspace-glass', '')
document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
window.writes = []
window.reads = []
window.scenario = 'normal'
const api = {
  async upstreamChannels() { return { items:[{ id:'aicost', name:'legacy', adapter:'aicost' }, channel] } },
  async upstreamModels() { return { items:[{ id:'snapshot', source_scope:channel.credential_scope }] } },
  async upstreamModelCatalog() { return { video:[{ model_id:modelId, upstream_spec:{} }, ...(view === 'picker' ? [] : [flexCatalog])],
    image:[{ model_id:'gpt-image-2.6', upstream_spec:{} }, photo], text:[{ model_id:'glm-5.3-flash', upstream_spec:{} }],
    other:[...Array.from({ length:84 }, (_, i) => ({ model_id:'catalog-only-' + i, upstream_spec:{} })), generic] } },
  async upstreamModelVisibility() { window.writes.push('unexpected legacy visibility'); return { model_ids:[] } },
  async capabilityPresets() { return { items:[video, image, text] } },
  async modelConfiguration(id) {
    window.reads.push(id)
    if (id === solDraft.offering_id) {
      const edit = window.writes.findLast(write => write.id === id)
      const statement = view === 'statement-existing'
      return { ...solDraft, public_description:'', revision:1, config_token:'sol-token', model_type:'text',
        text_features:[{ protocol:'openai_chat', mode:'native', streaming:statement, image_input:true }],
        publication_ready:false, supports_markup_edit:true, ...(statement ? { pricing_rule:solBase } : {}), template:{ schema_version:1, model_id:id, capabilities:[text] },
        xiaoxiao_price_policy:{ mode:edit ? 'follow' : 'fixed', status:edit ? 'held' : 'fixed', markup_percent:edit?.markup_percent,
          catalog_sequence:8, can_set_markup:true, can_apply_markup:statement, advertised_rates:solRates, raw_price:solRawPrice,
          ...(statement ? { provisional_price:true, provisional_base_rule:solBase } : {}) } }
    }
    if (id === flexDraft.offering_id || id === opusDraft.offering_id) {
      const isOpus = id === opusDraft.offering_id
      const edit = window.writes.findLast(write => write.id === id && write.markup_percent !== undefined)
      return { ...(isOpus ? opusDraft : flexDraft), public_description:'', revision:edit ? 2 : 1, config_token:edit ? 'v2' : 'v1',
        model_type:isOpus ? 'text' : 'video', request_protocol:isOpus ? 'openai_chat' : 'openai_videos', publication_ready:false, supports_markup_edit:true,
        template:{ schema_version:1, model_id:id, capabilities:[isOpus ? text : flexVideo] },
        xiaoxiao_price_policy:{ mode:edit ? 'follow' : 'fixed', status:edit ? 'waiting' : 'fixed', markup_percent:edit?.markup_percent, catalog_sequence:8,
          can_set_markup:true, can_apply_markup:false, ...(isOpus ? { advertised_base_rule:opusCost } : { evidence_reason:'unsupported_resolution_tier', resolution_rates:flexRates }) } }
    }
    if (id === textDraft.offering_id) {
      const edit = window.writes.find(write => write.id === id && write.markup_percent !== undefined)
      return { ...textDraft, public_description:'', revision:window.writes.length + 1, config_token:'text-token', model_type:'text',
        upstream_model_id:textId, supports_markup_edit:true, pricing_rule:edit ? { unit:'token', per_1000000_input:'0.0000033', per_1000000_output:'0.0135795' }
          : { unit:'token', per_1000000_uncached_input:'0.001', per_1000000_output:'0.002', per_1000000_cache_read:'0', per_1000000_cache_write:'0.001' },
        template:{ schema_version:1, model_id:id, capabilities:[text] },
        xiaoxiao_price_policy:{ mode:'follow', status:edit ? 'applied' : 'held', reason:edit ? undefined : 'pricing_basis_changed', markup_percent:'10', catalog_sequence:8, cost_reference:textCost } }
    }
    if (id === legacyDraft.offering_id) {
      const edit = window.writes.find(write => write.id === id && write.markup_percent !== undefined)
      return { ...legacyDraft, public_description:'', revision:window.writes.length + 1, config_token:'legacy-token', model_type:'video',
        upstream_model_id:modelId, publication_ready:false, supports_markup_edit:true,
        ...(view === 'platform-follow' ? { reference_rule:{ unit:'second', per_second:'0.67' } } : {}),
        pricing_rule:{ unit:'second', per_second:edit?.markup_percent === '0' ? '0.67' : '0.737' },
        template:{ schema_version:1, model_id:id, capabilities:[{ ...video, parameters:[prompt, { name:'duration_seconds', label:'时长（秒）', type:'integer', required:true, minimum:4, maximum:30 }] }] },
        xiaoxiao_price_policy:{ mode:edit || view === 'platform-follow' ? 'follow' : 'fixed', status:edit ? 'applied' : 'fixed', markup_percent:edit?.markup_percent ?? '10', catalog_sequence:8, cost_reference:cost } }
    }
    return { ...published, public_description:'', revision:1, model_type:'image', template:{ schema_version:1, model_id:id, capabilities:[image] } }
  },
  async xiaoxiaoCatalogPriceEvidence() {
    if (window.scenario === 'read-error') throw new Error('offline')
    if (window.scenario === 'superseded') return { items:{} }
    return { items:{ [modelId]:{ state:'confirmed', protocol:'openai_videos', execution_protocol:'openai_videos', basis:'video_480p_seconds', base_rule:cost },
      [omniId]:{ state:'confirmed', protocol:'openai_videos', execution_protocol:'openai_videos', basis:'video_output_seconds', base_rule:cost },
      [genericId]:{ state:'confirmed', protocol:'openai_videos', basis:'video_480p_seconds', base_rule:cost },
      [textId]:{ state:'confirmed', protocol:'openai_chat', execution_protocol:'openai_chat', basis:'token_input_output', base_rule:textCost },
      [haikuId]:{ state:'confirmed', protocol:'openai_chat', execution_protocol:'openai_chat', basis:'token_input_output', base_rule:{ unit:'token', per_1000000_input:'0.104', per_1000000_output:'0.52' },
        advertised_rates:[{ tier:'base', dimension:'input', unit:'per_1m_tokens', rate:'0.104' }, { tier:'base', dimension:'output', unit:'per_1m_tokens', rate:'0.52' }] },
      [solId]:{ state:'unconfirmed', protocol:'openai_chat', reason:'unsupported_token_tier', advertised_rates:solRates, raw_price:solRawPrice,
        ...(view === 'statement-new' ? { statement_protocol:'openai_chat', provisional_base_rule:solBase } : {}) },
      [opusId]:{ state:'confirmed', protocol:'openai_chat', basis:'token_input_output', base_rule:opusCost, raw_price:'输入 ¥0.416/1M · 输出 ¥2.08/1M' },
      [missingTextId]:{ state:'unconfirmed', protocol:'openai_chat', reason:'token_rates_missing', raw_price:'输入 ¥1/M', advertised_base_rule:{ unit:'token', per_1000000_input:'1' } },
      [complexId]:{ state:'unconfirmed', protocol:'openai_chat', raw_price:'按上下文阶梯与输入类型组合计价' },
      [flexId]:{ state:'unconfirmed', protocol:'openai_videos', reason:'unsupported_resolution_tier', resolution_rates:flexRates } }, catalog_sequence:8 }
  },
  async createModelConfiguration(input) {
    window.writes.push(input)
    if (window.scenario === 'conflict') throw new ApiError('目录在确认售价前已更新，请重新读取上游成本并复核。'.repeat(6), 409, 'CATALOG_SNAPSHOT_STALE')
    return { status:'unpublished' }
  },
  async saveModelConfiguration(id, input) {
    window.writes.push({ id, ...input })
    if (window.scenario === 'conflict' || window.scenario === 'different-config') throw new ApiError('目录在确认售价前已更新，请重新读取上游成本。', 409, 'CATALOG_SNAPSHOT_STALE')
    return api.modelConfiguration(id)
  },
  async xiaoxiaoPriceFollow() {
    return { mode:'fixed', status:'fixed', can_set_markup:true, can_apply_markup:false, revision:window.scenario === 'different-config' ? 2 : 1,
      config_token:'v1', catalog_sequence:9, advertised_base_rule:{ unit:'token', per_1000000_input:'0.42', per_1000000_output:'2.1' } }
  },
}
if (new URL(location.href).searchParams.get('scenario') === 'read-error') window.scenario = 'read-error'
const newModel = { modelId, modelType:'video', requestProtocol:'openai_videos', channel, snapshotId:'snapshot' }
const view = new URL(location.href).searchParams.get('view')
const state = { api, upstreamOfferings:[published] }
const app = createApp({ setup() { const picked = ref(), catalogModel = ref(); return () => h(ConfigProvider, { componentSize:'small', theme:{ algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm } }, { default: () => {
  if (view === 'public-price') return h(PublicPrice, { price:{ unit:'token', rule:'每 100 万 Token 参考积分：输入（含缓存） 0.00000449999997，输出 0.01851749987655；按实际用量结算' } })
  if (view === 'flex-existing') return h(Panel, { state, offering:flexDraft, modelId:flexDraft.offering_id, modelType:'video', blocker:'', initialTab:'price' })
   if (view === 'public-statement') return h(PublicPrice, { price:{ unit:'token', provisional:true,
     rule:'以下为起步参考价，不是报价或扣费上限；最终积分以结算为准。每 100 万 Token 参考积分：输入（含缓存） 0.169，输出 0.845' } })
   if (view === 'public-video-minimum') return h(PublicPrice, { price:{ unit:'second', provisional:true,
     rule:new URL(location.href).searchParams.has('unavailable') ? '以下为起步参考价，不是报价或扣费上限；最终积分以结算为准。按实际用量结算；暂无法提供价格预估'
       : '以下为起步参考价，不是报价或扣费上限；最终积分以结算为准。最低 0.055500000555 积分 / 秒；目录估算按所选分辨率和时长计算。' } })
   if (view === 'sol-existing' || view === 'statement-existing') return h(Panel, { state, offering:solDraft, modelId:solDraft.offering_id, modelType:'text', blocker:'', initialTab:'price' })
   if (view === 'sol-new' || view === 'statement-new') return h(Panel, { state, newModel:{ ...newModel, modelId:solId, modelType:'text', requestProtocol:'openai_chat', catalogModel:solCatalog }, modelId:solId, modelType:'text', blocker:'', initialTab:view === 'statement-new' ? 'price' : undefined })
  if (view === 'legacy' || view === 'platform-fixed' || view === 'platform-follow') return h(Panel, { state, offering:legacyDraft, modelId:legacyDraft.offering_id, modelType:'video', blocker:'', initialTab:'price' })
   if (view === 'text-basis-change') return h(Panel, { state, offering:textDraft, modelId:textDraft.offering_id, modelType:'text', blocker:'', initialTab:'price' })
   if (view === 'opus-existing') return h(Panel, { state, offering:opusDraft, modelId:opusDraft.offering_id, modelType:'text', blocker:'', initialTab:'price' })
  if (view === 'flex-new') return h(Panel, { state, newModel:{ ...newModel, modelId:flexId, catalogModel:flexCatalog }, modelId:flexId, modelType:'video', blocker:'', initialTab:'price' })
  if (view === 'omni-new') return h(Panel, { state, newModel:{ ...newModel, modelId:omniId, catalogModel:omniCatalog }, modelId:omniId, modelType:'video', blocker:'' })
    if (view === 'text-two-rate' || view === 'text-missing' || view === 'haiku' || view === 'opus-new' || view === 'complex') {
      const id = { haiku:haikuId, 'text-two-rate':textId, 'text-missing':missingTextId, 'opus-new':opusId, complex:complexId }[view]
    return h(Panel, { state, newModel:{ ...newModel, modelId:id, modelType:'text', requestProtocol:'openai_chat' }, modelId:id, modelType:'text', blocker:'', initialTab:'price' })
  }
  if (view !== 'picker') return h(Panel, { state, newModel, modelId, modelType:'video', blocker:'' })
  if (!picked.value) return h(Picker, { state, onConfigure:(selection, catalog) => { picked.value = selection; catalogModel.value = catalog } })
  const selected = picked.value
  return h(Panel, selected.channel ? { state, newModel:selected, modelId:selected.modelId, modelType:selected.modelType, blocker:'' }
    : { state, offering:selected, modelId:selected.offering_id, modelType:'image', catalogModel:catalogModel.value, blocker:'' })
} }) } })
app.use(Antd)
 app.mount('#app')
 if (view === 'haiku') observeWorkspaceDataMotion(document.body)`

const html = '<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/fixture-price-follow.js"></script></html>'
let server, browser
try {
  server = await createServer({ root, configFile: false, envFile: false, logLevel: 'error',
    plugins: [vue(), { name: 'xiaoxiao-price-fixture', configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url?.split('?')[0] !== '/price-follow-test') return next()
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
        res.end(html)
      })
    }, resolveId(id) { if (id === '/fixture-price-follow.js') return id }, load(id) { if (id === '/fixture-price-follow.js') return fixture } }],
    server: { host: '127.0.0.1', port: 0, hmr: false },
  })
  await server.listen()
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
  for (const width of [1280, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 800 } })
    page.setDefaultTimeout(8000)
    if (process.env.PRICE_FIXTURE_CASE === 'text-cache-pricing') {
      for (const appearance of ['light', 'dark']) {
        await page.goto(`${origin}/price-follow-test?appearance=${appearance}&view=text-two-rate`)
        assert.equal(await page.getByRole('checkbox', { name:'单独配置缓存价格' }).count(), 0)
        await page.getByLabel('上游参考价（元） · 每百万未缓存输入 Token').waitFor()
        await page.getByLabel('上游参考价（元） · 每百万缓存读取 Token').waitFor()
        await page.getByLabel('上游参考价（元） · 每百万缓存写入 Token').waitFor()
        assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      }
      await page.close()
      console.log(`Text cache pricing passed in light/dark at ${width}px`)
      continue
    }
    if (process.env.PRICE_FIXTURE_CASE === 'text-features') {
      for (const appearance of ['light', 'dark']) {
        for (const view of ['sol-existing', 'statement-existing']) {
          await page.goto(`${origin}/price-follow-test?appearance=${appearance}&view=${view}`)
          await page.getByRole('tab', { name:'模型配置' }).click()
          const section = page.getByRole('region', { name:'文本能力' })
          await section.waitFor()
          const stream = section.getByRole('switch', { name:'流式输出' })
          const image = section.getByRole('switch', { name:'图片输入' })
          assert.equal(await stream.isDisabled(), true)
          assert.equal(await image.isDisabled(), true)
          assert.equal(await stream.getAttribute('aria-checked'), String(view === 'statement-existing'))
          assert.equal(await image.getAttribute('aria-checked'), 'true')
          for (const control of [stream, image]) {
            const dimensions = await control.evaluate(el => ({
              width: el.getBoundingClientRect().width,
              minimum: Number.parseFloat(getComputedStyle(el).minWidth),
            }))
            assert.equal(dimensions.width, dimensions.minimum, 'Switch should retain its Ant default width')
          }
          assert.equal(await section.evaluate(el => el.getBoundingClientRect().right <= innerWidth), true)
          if (process.env.TEXT_FEATURE_SCREENSHOT && view === 'statement-existing') {
            await page.screenshot({ path: `${process.env.TEXT_FEATURE_SCREENSHOT}-${width}-${appearance}.png` })
          }
        }
      }
      await page.close()
      console.log(`Text capability switches passed in light/dark at ${width}px`)
      continue
    }
    if (process.env.PRICE_FIXTURE_CASE === 'platform-reference') {
      for (const appearance of ['light', 'dark']) {
        for (const [view, label] of [['platform-fixed', '平台固定价格'], ['platform-follow', '上游账单加价']]) {
          await page.goto(`${origin}/price-follow-test?appearance=${appearance}&view=${view}`)
          const radio = page.getByRole('radio', { name:label })
          await radio.waitFor()
          assert.equal(await radio.isChecked(), true, `${view} at ${width}px`)
          assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
        }
      }
      await page.close()
      console.log(`Platform price modes passed in light/dark at ${width}px`)
      continue
    }
    for (const appearance of ['light', 'dark']) {
      const fixture = `${origin}/price-follow-test?appearance=${appearance}&view=public-video-minimum`
      await page.goto(fixture)
      const price = page.getByRole('region', { name:'起步参考价' })
      await price.getByText('最低参考价', { exact:true }).waitFor()
      await price.getByText('0.055500000555', { exact:true }).waitFor()
      await price.getByText('积分 / 秒', { exact:true }).waitFor()
      await price.getByText(/按所选分辨率和时长计算。仅为起步参考，不是报价或扣费上限/).waitFor()
      assert.ok(await price.evaluate(el => document.documentElement.scrollWidth <= innerWidth && el.scrollWidth <= el.clientWidth))
      await page.goto(`${fixture}&unavailable=1`)
      await price.getByText(/暂无法提供价格预估/).waitFor()
      assert.equal(await price.locator('dd').count(), 0)
    }
    if (process.env.PRICE_FIXTURE_CASE === 'public-video-minimum') {
      await page.close()
      console.log(`Public video minimum price passed in light/dark at ${width}px`)
      continue
    }
    const url = `${origin}/price-follow-test?appearance=${width === 390 ? 'dark' : 'light'}`
    const submit = page.getByRole('button', { name: '保存配置' })
    await page.goto(`${url}&view=flex-new`)
    await page.getByRole('link', { name:'模型能力' }).click()
    const uploads = page.getByRole('region', { name:'上传素材' })
    const audio = uploads.getByRole('switch', { name:'启用参考音频', exact:true })
    await audio.waitFor()
    assert.deepEqual(await uploads.getByRole('switch').evaluateAll(nodes => nodes.map(node => node.getAttribute('aria-label'))),
      ['启用参考图片','启用参考视频','启用参考音频'])
    await audio.focus()
    await audio.press('Space')
    assert.equal(await audio.getAttribute('aria-checked'), 'true')
    assert.equal(await uploads.getByRole('spinbutton', { name:'参考音频最多数量' }).inputValue(), '3')
    assert.ok(await uploads.evaluate(node => node.scrollWidth <= node.clientWidth))
    await submit.click()
    assert.deepEqual(await page.evaluate(() => window.writes[0].template.capabilities[0].inputs.map(i => i.name)), ['reference_audios'])

    await page.goto(`${url}&view=flex-existing`)
    await page.getByRole('link', { name:'模型能力' }).click()
    const images = uploads.getByRole('switch', { name:'启用参考图片', exact:true })
    await images.waitFor()
    assert.equal(await images.isDisabled(), true)
    assert.equal(await uploads.getByText('image_urls', { exact:true }).isVisible(), false)
    await uploads.getByText('已保存 2 项参考图片配置', { exact:true }).click()
    await uploads.getByRole('spinbutton', { name:'image_urls最多数量' }).waitFor()
    assert.ok(await uploads.evaluate(node => node.scrollWidth <= node.clientWidth))
    if (process.env.MEDIA_SCREENSHOT_DIR) await page.screenshot({ path:`${process.env.MEDIA_SCREENSHOT_DIR}/xiaoxiao-media-${width}.png` })
    await submit.click()
    assert.deepEqual(await page.evaluate(() => window.writes[0].template.capabilities[0].inputs.map(i => [i.name,i.max_count])), [['image_urls',2],['style_references',3]])

    await page.goto(`${url}&view=omni-new`)
    await page.getByText(/1080p：3–11 秒/).waitFor()
    assert.equal(await uploads.count(), 0, 'advisory image descriptions do not enable unsupported uploads')
    assert.equal(await page.getByRole('switch', { name:'启用生成音轨' }).count(), 0)
    await page.getByRole('link', { name:'计费设置' }).click()
    await page.getByRole('table', { name:'价格参考估算' }).getByText('0.67', { exact:true }).first().waitFor()
    await page.getByLabel('加价百分比', { exact:true }).fill('0')
    await submit.click()
    const omniWrite = await page.evaluate(() => window.writes[0])
    assert.equal(omniWrite.model_id, 'Gemini Omni 1.2 Flash')
    assert.equal(omniWrite.request_protocol, 'openai_videos')
    assert.equal(omniWrite.markup_percent, '0')
    assert.deepEqual(omniWrite.template.capabilities[0].inputs, [])
    assert.deepEqual(omniWrite.template.capabilities[0].parameters.map(({name}) => name), ['prompt','duration_seconds','resolution','aspect_ratio'])

    await page.goto(`${url}&view=flex-existing`)
    const backendReason = page.getByText('当前视频规格的结算费率尚未就绪。'.repeat(8), { exact:true })
    await backendReason.waitFor()
    await page.getByLabel('加价百分比', { exact:true }).fill('0')
    await submit.click()
    await page.getByText('已保存加价：0%', { exact:true }).waitFor()
    assert.equal(await page.getByText('暂无可用于计费的平台售价。', { exact:true }).isVisible(), true)
    assert.equal(await backendReason.isVisible(), true)
    assert.equal(await page.getByText(/请先保存平台售价/).count(), 0)
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `Publication feedback wraps at ${width}px`)

    await page.goto(`${url}&view=picker`)
    await page.getByText('全部 (89)', { exact:true }).waitFor()
    await page.getByRole('textbox', { name:'搜索可添加的模型' }).fill('catalog-only-84')
    await page.getByRole('radio', { name:'选择 catalog-only-84' }).check()
    await page.getByRole('button', { name:'继续配置' }).click()
    const duration = page.getByRole('switch', { name:'启用时长（秒）' })
    await duration.waitFor()
    assert.equal(await duration.getAttribute('aria-checked'), 'true', 'an exact endpoint and unambiguous range prefill the new draft')
    assert.equal(await page.getByRole('switch', { name:'启用分辨率' }).getAttribute('aria-checked'), 'false', 'non-exhaustive examples are not applied')
    assert.equal(await page.getByRole('switch', { name:'启用生成音轨' }).getAttribute('aria-checked'), 'false', 'other advertised defaults are not enabled')
    assert.equal(await page.getByText(/上游目录参考|原始目录声明/).count(), 0)
    assert.equal(await page.getByLabel(/必填设置|默认值/).count(), 0)
    const max = page.getByRole('spinbutton', { name:'时长（秒）最大值' })
    await max.fill('6')
    await max.press('Tab')
    assert.equal(await page.getByRole('switch', { name:'启用参考图片', exact:true }).getAttribute('aria-checked'), 'false')
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `Configuration wraps at ${width}px`)
    await page.getByRole('link', { name:'计费设置' }).click()
    await page.getByText('此报价暂不能用于计费，可以先保存加价。').waitFor()
    assert.equal(await page.getByLabel('加价百分比', { exact:true }).count(), 1, 'edit percent even without executable evidence')
    assert.deepEqual(await page.evaluate(() => window.writes), [])
    await submit.click()
    const genericWrite = await page.evaluate(() => window.writes[0])
    assert.equal(genericWrite.model_id, 'catalog-only-84')
    assert.equal(genericWrite.markup_percent, undefined)
    assert.deepEqual(genericWrite.template.capabilities[0].inputs, [])
    assert.deepEqual(genericWrite.template.capabilities[0].parameters[1], { name:'duration_seconds', label:'时长（秒）', type:'integer', minimum:2, maximum:6, required:false })
    await page.goto(`${url}&view=picker`)
    await page.getByRole('textbox', { name:'搜索可添加的模型' }).fill('gpt-image-2')
    await page.getByRole('row').filter({ has:page.getByText('gpt-image-2', { exact:true }) }).getByRole('radio').check()
    await page.getByRole('button', { name:'继续配置' }).click()
    const sizeSwitch = page.getByRole('switch', { name:'启用尺寸' })
    const qualitySwitch = page.getByRole('switch', { name:'启用质量' })
    await sizeSwitch.waitFor()
    assert.equal(await sizeSwitch.getAttribute('aria-checked'), 'true')
    assert.equal(await qualitySwitch.getAttribute('aria-checked'), 'true')
    for (const label of ['启用输出格式', '启用生成数量', '启用参考图片', '启用内容审核']) {
      assert.equal(await page.getByRole('switch', { name:label }).count(), 0, label)
    }
    assert.equal(await page.getByText(/上架前需关闭此项|选项数量无效/).count(), 0)
    assert.equal(await page.getByText('2K', { exact:true }).count(), 0)
    assert.equal(await page.getByLabel(/必填设置|默认值/).count(), 0)
    const qualityRow = qualitySwitch.locator('..')
    for (const value of ['standard', 'medium', 'high', 'auto']) {
      await qualityRow.locator('.ant-tag').filter({ hasText: new RegExp('^' + value + '$') }).locator('.ant-tag-close-icon').click()
    }
    assert.equal(await qualitySwitch.getAttribute('aria-checked'), 'false', 'removing the final option does not keep an invalid enum')
    await qualitySwitch.click()
    assert.equal(await qualitySwitch.getAttribute('aria-checked'), 'true')
    await qualityRow.locator('.ant-tag').filter({ hasText:/^medium$/ }).locator('.ant-tag-close-icon').click()
    await qualityRow.getByRole('button', { name:'＋ medium' }).click()
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `Image configuration wraps at ${width}px`)
    assert.deepEqual(await page.evaluate(() => window.writes), [])
    await submit.click()
    const photoWrite = await page.evaluate(() => window.writes[0])
    assert.deepEqual(photoWrite.template.capabilities[0].parameters.map(field => [field.name, field.options]), [['prompt', undefined], ['size', ['1024x1024', '1536x1024', '2048x2048']], ['quality', ['standard', 'high', 'auto', 'medium']]])
    await page.goto(`${url}&view=picker`)
    await page.getByRole('textbox', { name:'搜索可添加的模型' }).fill('gpt-image-2.6')
    await page.getByRole('radio', { name:'选择 gpt-image-2.6' }).check()
    await page.getByRole('button', { name:'打开现有配置' }).click()
    await page.getByRole('heading', { name:'模型配置' }).waitFor()
    await page.waitForFunction(() => window.reads.includes('published-gpt'))
    assert.deepEqual(await page.evaluate(() => window.writes), [])
    await page.goto(url)
    await page.getByRole('region', { name:'模型配置内容' }).waitFor()
    await page.getByRole('button', { name:'＋ 9:16' }).click()
    assert.equal(await page.getByRole('region', { name:'上传素材' }).count(), 0)
    assert.equal(await page.getByRole('button', { name:/720p|1080p/ }).count(), 0)
    await page.getByRole('link', { name:'计费设置' }).click()
    assert.equal(await page.getByRole('radiogroup', { name: '定价方式' }).count(), 0)
    assert.deepEqual(await page.evaluate(() => window.writes), [])
    const markup = page.getByLabel('加价百分比', { exact: true })
    await markup.waitFor()
    const markupBox = await markup.locator('..').boundingBox()
    assert.ok(markupBox && markupBox.width >= 125 && markupBox.width <= 175, `Compact percentage control at ${width}px`)
    assert.equal(await markup.inputValue(), '')
    assert.equal(await submit.isDisabled(), false, 'blank saves an unpriced draft')
    await markup.fill('12.5')
    await page.getByRole('cell', { name:'0.75375' }).waitFor()
    assert.equal(await page.locator('[id^="model-rate-"]').count(), 0)
    await page.evaluate(() => { window.scenario = 'conflict' })
    await submit.click()
    const alert = page.locator('.operations-footer').getByText(/目录在确认售价前已更新/)
    await alert.waitFor()
    assert.equal(await markup.inputValue(), '12.5')
    const write = await page.evaluate(() => window.writes.at(-1))
    assert.equal(write.price_mode, undefined)
    assert.equal(write.markup_percent, '12.5')
    assert.equal(write.expected_catalog_sequence, 8)
    assert.equal(write.pricing_rule, undefined)
    assert.deepEqual(write.template.capabilities[0].parameters.find(({ name }) => name === 'aspect_ratio').options, ['16:9', '9:16'])
    const errorBox = await alert.boundingBox()
    const buttonBox = await submit.boundingBox()
    assert.ok(buttonBox.y - errorBox.y - errorBox.height >= 14, `Error-to-action spacing at ${width}px`)
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `No horizontal overflow at ${width}px`)
    assert.ok(await submit.isDisabled())
    await page.evaluate(() => { window.scenario = 'superseded' })
    await page.getByRole('button', { name:'重新读取参考成本' }).click()
    await page.getByText(/无法读取目录报价/).waitFor()
    assert.equal(await submit.isDisabled(), true, 'a snapshot response with no matching sequence cannot bypass CAS')
    assert.equal(await markup.inputValue(), '12.5')
    await page.evaluate(() => { window.scenario = 'normal' })
    await page.getByRole('button', { name:'重试读取' }).click()
    await page.getByRole('cell', { name:'0.75375' }).waitFor()
    assert.equal(await submit.isDisabled(), false)
    await page.goto(`${url}&scenario=read-error`)
    await page.getByRole('link', { name:'计费设置' }).click()
    await page.getByText(/无法读取目录报价/).waitFor()
    assert.equal(await markup.count(), 1)
    assert.equal(await submit.isDisabled(), false, 'catalog read failure still permits an unpriced draft')
    await markup.fill('25')
    assert.equal(await submit.isDisabled(), true, 'unconfirmed response cannot bypass a failed quote read')
    await page.evaluate(() => { window.scenario = 'normal' })
    await page.getByRole('button', { name: '重试读取' }).click()
    await page.getByRole('cell', { name:'0.67' }).waitFor()
    assert.equal(await page.getByLabel('加价百分比', { exact:true }).isDisabled(), false)
    assert.deepEqual(await page.evaluate(() => window.writes), [])
    await page.goto(`${url}&view=legacy`)
    await markup.waitFor()
    assert.equal(await markup.inputValue(), '', 'an old fixed markup is not automatically opted in')
    assert.equal(await page.getByRole('cell', { name:'0.737' }).count(), 1)
    await submit.click()
    await page.waitForFunction(() => window.writes.length === 1)
    assert.equal((await page.evaluate(() => window.writes[0])).markup_percent, undefined)
    await markup.fill('0')
    await submit.click()
    await page.waitForFunction(() => window.writes.length === 2)
    const activation = await page.evaluate(() => window.writes[1])
    assert.equal(activation.markup_percent, '0')
    assert.equal(activation.expected_catalog_sequence, 8)
    assert.equal(activation.price_mode, undefined)
    for (const view of ['flex-new', 'flex-existing']) {
      await page.goto(`${url}&view=${view}`)
      const reference = page.getByRole('region', { name:'上游分辨率报价' })
      const note = reference.getByText(/分档报价仅供参考/)
      await note.waitFor()
      const spacing = await note.evaluate(element => element.nextElementSibling.offsetTop - element.offsetTop - element.offsetHeight)
      assert.ok(spacing >= 14, `Reference note spacing at ${width}px (got ${spacing}px)`)
      assert.equal(await page.getByRole('radio', { name:'跟随上游' }).count(), 0)
      await markup.fill('25')
      assert.equal(await reference.getByRole('columnheader', { name:'目录单价（元/秒）' }).count(), 1)
      assert.equal(await reference.getByRole('columnheader', { name:'加价预览（积分/秒）' }).count(), 1)
      assert.deepEqual(await reference.locator('tbody tr').allTextContents(), ['480p0.03080.0385', '720p0.04930.061625', '768p0.05550.069375', '960p0.09250.115625', '1080p0.10480.131'])
      assert.deepEqual(await page.evaluate(() => window.writes), [])
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && document.querySelector('.description-pane').scrollWidth <= document.querySelector('.description-pane').clientWidth), `Reference table stays within the modal at ${width}px`)
      await submit.click()
      await page.waitForFunction(() => window.writes.length === 1)
      const draft = await page.evaluate(() => window.writes[0])
      assert.equal(draft.markup_percent, '25')
      assert.equal(draft.expected_catalog_sequence, 8)
      for (const key of ['price_mode', 'pricing_rule']) assert.equal(draft[key], undefined, `reference never writes ${key} (${view})`)
    }
    await page.goto(`${url}&view=haiku`)
    const quote = page.getByRole('table', { name:'价格参考估算' })
    const inputRow = quote.getByRole('row').filter({ has:page.getByRole('rowheader', { name:'未缓存输入 / 百万 Token' }) })
    const outputRow = quote.getByRole('row').filter({ has:page.getByRole('rowheader', { name:'输出 / 百万 Token' }) })
    await inputRow.getByRole('cell').first().waitFor()
    assert.equal(await page.getByRole('region', { name:'上游目录报价' }).count(), 0, 'a complete executable rule does not repeat an identical advertised table')
    assert.deepEqual(await inputRow.getByRole('cell').allTextContents(), ['0.104', '0.104'])
    assert.deepEqual(await outputRow.getByRole('cell').allTextContents(), ['0.52', '0.52'])
    assert.equal(await markup.inputValue(), '')
    assert.equal(await quote.locator('tbody tr[data-workspace-data-waiting]').count(), 0)
    await markup.fill('30')
    await quote.getByRole('cell', { name:'0.1352', exact:true }).waitFor()
    await quote.getByRole('cell', { name:'0.676', exact:true }).waitFor()
    for (const view of ['opus-new', 'opus-existing']) {
      await page.goto(`${url}&view=${view}`)
      await inputRow.getByRole('cell').first().waitFor()
      assert.deepEqual(await inputRow.getByRole('cell').allTextContents(), ['0.416', '0.416'])
      assert.deepEqual(await outputRow.getByRole('cell').allTextContents(), ['2.08', '2.08'])
      assert.equal(await quote.getByRole('columnheader', { name:'当前售价（积分）' }).count(), 0, 'no executable price is not a live tariff')
      assert.ok(await markup.evaluate(el => el.getBoundingClientRect().bottom < document.querySelector('.price-estimate').getBoundingClientRect().top))
      await markup.fill('30')
      assert.deepEqual(await inputRow.getByRole('cell').allTextContents(), ['0.416', '0.5408'])
      assert.deepEqual(await outputRow.getByRole('cell').allTextContents(), ['2.08', '2.704'])
      await page.getByText('此报价暂不能用于计费，可以先保存加价。').waitFor()
      await submit.click()
      await page.waitForFunction(() => window.writes.length === 1)
      const write = await page.evaluate(() => window.writes[0])
      assert.equal(write.markup_percent, '30')
      assert.equal(write.expected_catalog_sequence, 8)
      assert.equal(write.pricing_rule, undefined)
      if (view === 'opus-existing') {
        assert.equal(write.expected_revision, 1)
        assert.equal(write.expected_config_token, 'v1')
        await page.getByRole('contentinfo').getByText('配置已保存。', { exact:true }).waitFor()
        await page.getByText('加价已保存，暂未用于计费。', { exact:true }).waitFor()
        assert.equal(await markup.inputValue(), '30', 'pending save displays the persisted percentage')
      }
    }
    await page.goto(`${url}&view=opus-existing`)
    await markup.fill('10')
    await page.evaluate(() => { window.scenario = 'conflict' })
    await submit.click()
    await page.getByRole('button', { name:'重新读取参考成本' }).waitFor()
    assert.equal(await submit.isDisabled(), true)
    assert.equal(await markup.inputValue(), '10')
    await page.getByRole('button', { name:'重新读取参考成本' }).click()
    await inputRow.getByRole('cell', { name:'0.462', exact:true }).waitFor()
    assert.equal(await submit.isDisabled(), false)
    await page.evaluate(() => { window.scenario = 'different-config' })
    await submit.click()
    await page.waitForFunction(() => window.writes.length === 2)
    const retry = await page.evaluate(() => window.writes[1])
    assert.equal(retry.expected_revision, 1)
    assert.equal(retry.expected_config_token, 'v1')
    assert.equal(retry.expected_catalog_sequence, 9)
    await page.getByRole('button', { name:'重新读取参考成本' }).click()
    await page.getByText('模型配置已变化，请重新打开窗口后再编辑。').waitFor()
    assert.equal(await submit.isDisabled(), true, 'a concurrently changed configuration is not silently rebased')
    assert.equal(await markup.inputValue(), '10')
    await page.goto(`${url}&view=text-two-rate`)
    await quote.getByRole('columnheader', { name:'目录报价（元）' }).waitFor()
    assert.equal(await page.getByLabel('加价百分比', { exact:true }).count(), 1)
    assert.equal(await quote.getByRole('row').count(), 3)
    assert.equal(await quote.getByRole('rowheader', { name:'未缓存输入 / 百万 Token' }).count(), 1)
    assert.equal(await quote.getByRole('rowheader', { name:'输出 / 百万 Token' }).count(), 1)
    assert.equal(await page.getByText(/缓存读取|缓存写入|缺少缓存|未核实|定价方式|固定售价/).count(), 0)
    await markup.fill('49.999999')
    await quote.getByRole('cell', { name:'0.00000449999997' }).waitFor()
    await quote.getByRole('cell', { name:'0.01851749987655' }).waitFor()
    assert.ok(await quote.evaluate(element => element.scrollWidth <= element.closest('.description-pane').clientWidth), `Two-rate table wraps at ${width}px`)
    await submit.click()
    await page.waitForFunction(() => window.writes.length === 1)
    const textDraft = await page.evaluate(() => window.writes[0])
    assert.equal(textDraft.model_id, 'glm-5.3-flash')
    assert.equal(textDraft.markup_percent, '49.999999')
    assert.equal(textDraft.expected_catalog_sequence, 8)
    assert.equal(textDraft.pricing_rule, undefined)
    await page.goto(`${url}&view=text-missing`)
    await page.getByText('此报价暂不能用于计费，可以先保存加价。').waitFor()
    assert.equal(await page.getByText(/缺少缓存|未核实/).count(), 0)
    await markup.fill('25')
    assert.deepEqual(await inputRow.getByRole('cell').allTextContents(), ['1', '1.25'])
    assert.deepEqual(await outputRow.getByRole('cell').allTextContents(), ['—', '—'])
    await submit.click()
    await page.waitForFunction(() => window.writes.length === 1)
    const missingDraft = await page.evaluate(() => window.writes[0])
    assert.equal(missingDraft.model_id, 'text-without-output-tariff')
    assert.equal(missingDraft.markup_percent, '25')
    assert.equal(missingDraft.expected_catalog_sequence, 8)
    for (const key of ['price_mode', 'pricing_rule']) assert.equal(missingDraft[key], undefined)
    await page.goto(`${url}&view=complex`)
    await page.getByText('同步原始报价：按上下文阶梯与输入类型组合计价', { exact:true }).waitFor()
    await markup.fill('25')
    assert.deepEqual(await quote.locator('tbody td').allTextContents(), ['—', '—'])
    for (const view of ['sol-new', 'sol-existing']) {
      await page.goto(`${url}&view=${view}`)
      if (view === 'sol-new') {
        const temperature = page.getByRole('switch', { name:'启用采样温度' })
        await temperature.waitFor()
        assert.equal(await temperature.getAttribute('aria-checked'), 'true', 'v2 parameter evidence can prefill the supported explicit temperature range')
        assert.equal(await page.getByRole('switch', { name:'启用最大输出 Token 数' }).getAttribute('aria-checked'), 'false', 'no fabricated limits for the unbounded integer')
        assert.equal(await page.getByText(/原始目录声明|描述证据/).count(), 0)
        await page.getByRole('link', { name:'计费设置' }).click()
      }
      const advisory = page.getByRole('region', { name:'上游目录报价' })
      const note = advisory.getByText(/不代表生效售价/)
      await note.waitFor()
      await markup.fill('12')
      assert.deepEqual(await advisory.locator('tbody tr').allTextContents(), [
        '标准档≤272K输入每百万 Token0.1690.18928', '标准档≤272K输出每百万 Token0.8450.9464', '标准档≤272K缓存读取每百万 Token0.008450.009464',
        '长上下文档>272K输入每百万 Token0.3380.37856', '长上下文档>272K输出每百万 Token1.26751.4196', '长上下文档>272K缓存读取每百万 Token0.01690.018928',
      ])
      assert.equal(await quote.count(), 0, 'advisory tiers replace empty legacy rows rather than looking executable')
      assert.equal(await advisory.getByRole('columnheader', { name:'当前售价（积分）' }).count(), 0)
      assert.ok(await note.evaluate(el => el.nextElementSibling.offsetTop - el.offsetTop - el.offsetHeight >= 14))
      assert.ok(await advisory.evaluate(el => document.documentElement.scrollWidth <= innerWidth && el.scrollWidth <= el.clientWidth))
      await advisory.getByText('查看同步原始报价').click()
      await advisory.getByText('输入¥0.169/M', { exact:false }).waitFor()
      await submit.click()
      await page.waitForFunction(() => window.writes.length === 1)
      const solWrite = await page.evaluate(() => window.writes[0])
      assert.equal(solWrite.markup_percent, '12')
      assert.equal(solWrite.expected_catalog_sequence, 8)
      assert.equal(solWrite.pricing_rule, undefined)
      if (view === 'sol-new') {
        assert.deepEqual(solWrite.template.capabilities[0].parameters.find(field => field.name === 'temperature'),
          { name:'temperature', label:'采样温度', type:'number', required:false, minimum:0, maximum:2 })
      } else {
        await page.getByText('加价已保存，暂未用于计费。', { exact:true }).waitFor()
        assert.equal(await markup.inputValue(), '12')
      }
    }
    for (const view of ['statement-new', 'statement-existing']) {
      await page.goto(`${url}&view=${view}`)
      const notice = page.getByText(/实际积分按与本次请求匹配的上游账单/)
      assert.equal(await notice.count(), 0)
      assert.equal(await page.getByText('留空按 0% 预览，不改变已保存的加价或售价。', { exact:true }).count(), 0)
      assert.equal(await page.getByText('已保存的起步参考价（积分）', { exact:true }).count(), 0)
      assert.equal(await page.getByText('目录起步估算 · 加价后（积分）', { exact:true }).count(), 0)
      await markup.fill('12')
      const advisory = page.getByRole('region', { name:'上游目录报价' })
      assert.deepEqual(await advisory.locator('tbody tr').allTextContents(), [
        '标准档≤272K输入每百万 Token0.1690.18928', '标准档≤272K输出每百万 Token0.8450.9464', '标准档≤272K缓存读取每百万 Token0.008450.009464',
        '长上下文档>272K输入每百万 Token0.3380.37856', '长上下文档>272K输出每百万 Token1.26751.4196', '长上下文档>272K缓存读取每百万 Token0.01690.018928',
      ])
      assert.equal(await quote.count(), 0)
      assert.ok(await advisory.evaluate(el => document.documentElement.scrollWidth <= innerWidth && el.scrollWidth <= el.clientWidth))
    }
    await page.goto(`${url}&view=public-statement`)
    const publicStatement = page.getByRole('region', { name:'起步参考价' })
    await publicStatement.getByText('0.169', { exact:true }).waitFor()
    await publicStatement.getByText(/结算账单为准；生成结果可先交付/).waitFor()
    await page.goto(`${url}&view=text-basis-change`)
    await page.getByText('目录计费维度已变更。填写并保存加价百分比可采用新报价；留空保留现价。').waitFor()
    assert.equal(await markup.inputValue(), '', 'saved percentage is not prefilled across billing bases')
    assert.equal(await quote.getByRole('row').count(), 3, 'historic cache rates do not leak into new quote')
    await submit.click()
    await page.waitForFunction(() => window.writes.length === 1)
    assert.equal(await page.evaluate(() => window.writes[0].markup_percent), undefined)
    await markup.fill('10')
    await quote.getByRole('cell', { name:'0.0000033' }).waitFor()
    await submit.click()
    await page.waitForFunction(() => window.writes.length === 2)
    assert.equal(await page.evaluate(() => window.writes[1].markup_percent), '10', 'explicitly re-entering the same percentage adopts the new basis')
    await page.goto(`${url}&view=public-price`)
    const publicPrice = page.getByRole('region', { name:'平台参考售价' })
    await publicPrice.getByText('输入（含缓存）', { exact:true }).waitFor()
    assert.equal(await publicPrice.getByText('0.00000449999997', { exact:true }).count(), 1)
    assert.equal(await publicPrice.getByText('输出', { exact:true }).count(), 1)
    assert.equal(await publicPrice.getByText('0.01851749987655', { exact:true }).count(), 1)
    assert.equal(await publicPrice.getByText(/缓存读取|缓存写入/).count(), 0)
    await page.close()
    console.log(`Xiaoxiao operator pricing flow passed at ${width}px`)
  }
} finally {
  await browser?.close()
  await server?.close()
}
