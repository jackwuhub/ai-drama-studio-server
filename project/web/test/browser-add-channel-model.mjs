import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const fixture = `
import { createApp, h, reactive, ref } from 'vue'
import Antd, { ConfigProvider } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import Picker from '/src/modules/model-diagnostics/AddChannelModelModal.vue'
import Page from '/src/modules/model-diagnostics/ModelOperationsPage.vue'
import Dialog from '/src/modules/model-diagnostics/ModelOperationsDialog.vue'
import Listings from '/src/modules/model-diagnostics/index.vue'
document.documentElement.dataset.theme = matchMedia('(prefers-color-scheme:dark)').matches ? 'dark' : 'light'
document.documentElement.dataset.workspaceGlass = ''
const channel = { id:'xiaoxiao', name:'笑笑', adapter:'xiaoxiao', credential_scope:'channel:xiaoxiao' }
const aicost = { id:'aicost', name:'AICost', adapter:'aicost', credential_scope:'channel:aicost', configured:true }
const legacy = { ...aicost, name:'旧渠道', credential_scope:'primary-token' }
const selection = ref(), operations = ref()
const showListings = ref(false)
const aicostView = location.search.includes('aicost')
window.calls = []
let attempt = 0
let saveAttempt = 0
const state = reactive({
  upstreamOfferings:[{ model_id:'same-model', display_name:'笑笑同名模型', offering_id:'old-xiaoxiao', capability:'text', status:'published', credential_scope:'channel:xiaoxiao' }],
  clearMessages(){}, explain:error=>error.message, formatTime:value=>value,
  async setUpstreamOfferingEnabled(id, enabled, scope) {
    window.calls.push('setUpstreamOfferingEnabled:' + id + ':' + enabled + ':' + scope)
    const item = this.upstreamOfferings.find(row => row.offering_id === id && row.credential_scope === scope)
    if (!item) throw new Error('Unscoped listing request')
    item.status = enabled ? 'published' : 'unpublished'
    return true
  },
  api:new Proxy({
  upstreamChannels:async()=>({items:[channel, legacy, location.search.includes('unconfigured') ? { ...aicost, configured:false } : aicost]}),
   upstreamModelIDs:async()=>({model_ids:['test-model','same-model','H3满血版','castor-midjourney-v7','claude-haiku-4.5'],model_categories:{'test-model':'text','H3满血版':'video','castor-midjourney-v7':'image','claude-haiku-4.5':'text'}}),
  aicostCandidates:async()=>{
    if (++attempt === 1) throw new Error('候选目录暂不可用。'.repeat(12))
    if (attempt === 2) return { source_scope:'channel:aicost', publishable:false, snapshot_status:'pending', candidates:[] }
    return { source_scope:'channel:aicost', publishable:false, snapshot_status:'ready', observed_at:'2026-12-27T16:00:00Z', candidates:[
      { model_id:'same-model', kind:'text', endpoint_labels:['上游标签不得回填'], evidence:[], reasons:[] },
      { model_id:'unknown-model', kind:'unknown' },
      { model_id:'long-image-' + 'id'.repeat(70), kind:'image' },
      { model_id:'a-video', kind:'video' },
      { model_id:'a-text', kind:'text' },
    ] }
  },
  capabilityPresets:async()=>({ items:[{ id:'text_chat', label:'Chat Completions', adapter:'openai_chat', parameters:[{ name:'prompt', label:'提示词', type:'text', required:true }], inputs:[], rules:[] }] }),
  createModelConfiguration:async(body, channel)=>{
    window.saved = { body, channel }
    if (++saveAttempt === 1) throw new Error('配置未通过服务端校验，请核对后重试。'.repeat(12))
    state.upstreamOfferings.push({ status:'unpublished', credential_scope:'channel:aicost', model_id:body.model_id,
      display_name:'AICost 同名模型', offering_id:'aicost-new', publication_status:'unpublished', current_configuration_revision:1,
      capability:'text', can_publish:true, price_ready:true, connectivity_status:'untested', available:false,
      pricing_rule:{ unit:'token', per_1000000_input:'0.46', per_1000000_output:'1.035' } })
    return { status:'unpublished', channel_scope:'channel:aicost', offering_id:'aicost-new' }
  },
}, { get(target, key) {
  if (typeof key !== 'string' || key.startsWith('__v')) return Reflect.get(target,key)
  return (...args)=>{ window.calls.push(key); if (!target[key]) throw new Error('Unexpected API: ' + key); return target[key](...args) }
} }) })
window.showListings = () => { showListings.value = true }
createApp({ render:()=>h(ConfigProvider, {componentSize:'small'}, {
  default:()=>showListings.value ? h(Listings, {state}) : selection.value && aicostView ? h(Dialog, {open:true,busy:false,title:'添加模型配置'}, {
    default:()=>h(Page, {ref:operations,state, modelId:selection.value.modelId, modelType:selection.value.modelType, newModel:selection.value, blocker:'', initialTab:'configuration', onCreated:result=>{window.created=result}}),
    footer:()=>h('div', {style:'display:grid;gap:14px'}, [
      operations.value?.message && h('span', {role:'status', style:'overflow-wrap:anywhere'}, operations.value.message),
      h('button', {disabled:!operations.value?.canSave,onClick:()=>operations.value?.save()}, '保存配置'),
    ]),
  }) : h(Picker, {state, onConfigure:value=>{window.configured=value; selection.value=value}})
}) }).use(Antd).mount('#app')
`
const server = await createServer({
  configFile:false, root:fileURLToPath(new URL('..', import.meta.url)), server:{host:'127.0.0.1',port:0},
  plugins:[vue(), { name:'picker-fixture',
    resolveId(id) { if (id === '/picker-fixture.js') return '\0picker-fixture' },
    load(id) { if (id === '\0picker-fixture') return fixture },
    configureServer(s) { s.middlewares.use((req,res,next)=>{
      if (req.url?.split('?')[0] === '/picker-check') {
        res.setHeader('Content-Type','text/html')
        res.end('<div id="app"></div><script type="module" src="/picker-fixture.js"></script>')
      } else next()
    }) },
  }],
})
await server.listen()
const browser = await chromium.launch({ executablePath:process.env.CHROME_BIN, headless:true })
try {
  for (const width of [1280,390]) for (const colorScheme of ['light','dark']) {
    const page = await browser.newPage({ viewport:{width,height:850}, colorScheme })
    await page.goto('http://127.0.0.1:' + server.httpServer.address().port + '/picker-check')
    await page.getByText('test-model',{exact:true}).click()
    assert.equal(await page.getByText('查看渠道参考').count(),0)
    assert.equal(await page.getByLabel('请求接口').count(),0)
    await page.getByRole('button',{name:'继续配置'}).click()
    assert.equal(await page.evaluate(()=>window.configured.channel.id),'xiaoxiao')
    assert.equal(await page.evaluate(()=>window.configured.requestProtocol),'openai_chat')
    await page.close()

    const unconfigured = await browser.newPage({ viewport:{width,height:850}, colorScheme })
    await unconfigured.goto('http://127.0.0.1:' + server.httpServer.address().port + '/picker-check?unconfigured')
    await unconfigured.getByLabel('渠道',{exact:true}).click()
    const unavailable = unconfigured.locator('.ant-select-item-option').filter({hasText:'AICost（未配置凭据）'})
    await unavailable.waitFor()
    assert.match(await unavailable.getAttribute('class'), /ant-select-item-option-disabled/)
    assert.deepEqual(await unconfigured.evaluate(()=>window.calls), ['upstreamChannels','upstreamModelIDs'])
    await unconfigured.close()

    const candidate = await browser.newPage({ viewport:{width,height:850}, colorScheme, reducedMotion:'reduce' })
    const errors = []
    candidate.on('pageerror', error => errors.push(error.message))
    await candidate.goto('http://127.0.0.1:' + server.httpServer.address().port + '/picker-check?aicost')
     await candidate.getByText('same-model',{exact:true}).waitFor()
     await candidate.getByText('H3满血版',{exact:true}).waitFor()
     assert.match(await candidate.getByRole('row').filter({hasText:'H3满血版'}).innerText(), /视频/)
     assert.match(await candidate.getByRole('row').filter({hasText:'castor-midjourney-v7'}).innerText(), /图片/)
     assert.match(await candidate.getByRole('row').filter({hasText:'claude-haiku-4.5'}).innerText(), /文本/)
    await candidate.getByText('same-model',{exact:true}).click()
    await candidate.getByRole('button',{name:'打开现有配置'}).waitFor()
    await candidate.getByLabel('渠道',{exact:true}).click()
    assert.equal(await candidate.getByText('旧渠道',{exact:true}).count(),0)
    await candidate.locator('.ant-select-item-option').filter({hasText:/^AICost$/}).click()
    const retry = candidate.getByRole('button',{name:/^重\s*试$/})
    await retry.waitFor({timeout:5000}).catch(async cause => {
      throw new Error(`${cause.message}\n${await candidate.locator('body').innerText()}\n${JSON.stringify({calls:await candidate.evaluate(()=>window.calls),errors})}`)
    })
    assert.ok(await candidate.getByRole('button',{name:'继续配置'}).isDisabled())
    const error = await candidate.getByRole('alert').boundingBox()
    const retryBox = await retry.boundingBox()
    assert.ok(retryBox.y - (error.y + error.height) >= 14, 'long error must not touch the retry action')
    await retry.click()
    await candidate.getByText('等待首次目录同步',{exact:true}).waitFor()
    await candidate.getByRole('button',{name:'重新读取'}).click()
    await candidate.getByText('same-model',{exact:true}).waitFor()
    await candidate.getByText(/最近同步：2026-12-27T16:00:00Z/).waitFor()
    const search = candidate.getByLabel('搜索可添加的模型')
    await search.fill('not-a-candidate')
    await candidate.getByText('暂无匹配的候选模型',{exact:true}).waitFor()
    await search.clear()
    await candidate.getByText('待确认 (1)',{exact:true}).click()
    assert.equal(await candidate.getByText('a-video',{exact:true}).count(),0)
    await candidate.getByText('unknown-model',{exact:true}).click()
    await candidate.getByText('该型号的类别待确认，确认后可继续配置。',{exact:true}).waitFor()
    assert.ok(await candidate.getByRole('button',{name:'继续配置'}).isDisabled())
    assert.equal(await candidate.getByLabel('请求接口',{exact:true}).count(),0)
    await candidate.getByText('文本 (2)',{exact:true}).click()
    await candidate.getByText('same-model',{exact:true}).click()
    assert.equal(await candidate.getByRole('button',{name:'打开现有配置'}).count(),0)
    assert.equal(await candidate.getByText(/上游标签不得回填/).count(),0)
    assert.equal(await candidate.getByLabel('请求接口',{exact:true}).count(),0)
    await candidate.getByRole('button',{name:'继续配置'}).click()
    const summary = candidate.getByRole('dialog',{name:'添加模型配置'})
    await summary.getByRole('tab',{name:'模型配置'}).waitFor()
    assert.equal(await summary.getByRole('tab',{name:'配置测试'}).count(),1)
    await candidate.waitForFunction(() => window.calls.includes('capabilityPresets'))
    assert.deepEqual(await candidate.evaluate(()=>window.calls), ['upstreamChannels','upstreamModelIDs','aicostCandidates','aicostCandidates','aicostCandidates','capabilityPresets'])
    assert.equal(await summary.getByRole('tab',{name:'渠道映射'}).count(),0)
    assert.equal(await summary.getByLabel('渠道映射 JSON').count(),0)
    await summary.getByRole('tab',{name:'配置测试'}).click()
    await summary.getByText(/开始测试会向 AICost 发起真实请求/).waitFor()
    await summary.getByRole('button',{name:'开始测试'}).waitFor()
    await summary.getByRole('tab',{name:'价格配置'}).click()
    await summary.getByLabel('加价百分比').fill('15')
    await summary.getByLabel(/上游参考价（元） · 每百万未缓存输入 Token/).fill('0.4')
    await summary.getByLabel(/上游参考价（元） · 每百万输出 Token/).fill('0.9')
    await summary.getByLabel(/上游参考价（元） · 每百万缓存读取 Token/).fill('0')
    await summary.getByLabel(/上游参考价（元） · 每百万缓存写入 Token/).fill('0')
    const save = summary.getByRole('button',{name:'保存配置'})
    await save.click()
    await summary.getByText(/配置未通过服务端校验/).waitFor()
    await save.click()
    await candidate.waitForFunction(()=>window.created?.offering_id === 'aicost-new')
    const { body, channel: savedChannel } = await candidate.evaluate(()=>window.saved)
    assert.equal(savedChannel,'aicost')
    assert.equal(body.channel_scope,'channel:aicost')
    assert.equal(body.price_mode,'platform_manual')
    assert.deepEqual(body.template.channel_mapping,{ version:1 })
    assert.deepEqual(body.pricing_rule,{ unit:'token', per_1000000_uncached_input:'0.4', per_1000000_output:'0.9', per_1000000_cache_read:'0', per_1000000_cache_write:'0' })
    assert.equal(body.markup_percent,'15')
    assert.equal(body.snapshot_id,undefined)
    assert.deepEqual(await candidate.evaluate(()=>window.configured), {
      channel: { id:'aicost', name:'AICost', adapter:'aicost', credential_scope:'channel:aicost', configured:true },
      modelId:'same-model', modelType:'text', requestProtocol:'openai_chat',
    })
    assert.deepEqual(await candidate.evaluate(()=>window.calls), ['upstreamChannels','upstreamModelIDs','aicostCandidates','aicostCandidates','aicostCandidates','capabilityPresets','createModelConfiguration','createModelConfiguration'])
    await candidate.evaluate(()=>window.showListings())
    await candidate.getByRole('tab',{name:'未上架 (1)'}).click()
    const aicostRow = candidate.getByRole('row').filter({hasText:'AICost 同名模型'})
    await aicostRow.getByText('可上架',{exact:true}).waitFor()
    await aicostRow.getByRole('button',{name:'上架',exact:true}).click()
    await candidate.getByText('确认按当前配置和售价上架？上架不会启用 AICost 生成。').waitFor()
    await candidate.getByRole('button',{name:/^(确\s*定|OK)$/}).click()
    await candidate.getByRole('tab',{name:'已上架 (2)'}).waitFor()
    await candidate.getByRole('row').filter({hasText:'笑笑同名模型'}).waitFor()
    await aicostRow.getByRole('button',{name:'下架',exact:true}).click()
    await candidate.getByRole('button',{name:/^(确\s*定|OK)$/}).click()
    await candidate.getByRole('tab',{name:'未上架 (1)'}).waitFor()
    assert.deepEqual((await candidate.evaluate(()=>window.calls)).filter(call => call.startsWith('setUpstreamOfferingEnabled')), [
      'setUpstreamOfferingEnabled:aicost-new:true:channel:aicost', 'setUpstreamOfferingEnabled:aicost-new:false:channel:aicost',
    ])
    assert.deepEqual(errors, [])
    await candidate.close()
  }
  console.log('Picker browser checks passed')
} finally { await browser.close(); await server.close() }
