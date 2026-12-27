// PLAYWRIGHT_MODULE=/path/to/playwright CHROME_BIN=/path/to/chrome node test/browser-model-operations-page.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h, ref } from 'vue'
import Antd, { ConfigProvider } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import Page from '/src/modules/model-diagnostics/ModelOperationsPage.vue'
import Dialog from '/src/modules/model-diagnostics/ModelOperationsDialog.vue'
const video = location.search.includes('video')
const template = video ? {schema_version:1, model_id:'offering', platform_owned:true, capabilities:[{id:'video_generation',adapter:'aicost_video',label:'视频',parameters:[{name:'prompt',label:'提示词',type:'text',required:true},{name:'size',label:'尺寸',type:'enum',required:false,options:['1024x1024']}],inputs:[],rules:[]}]} : {schema_version:1, model_id:'offering', capabilities:[{
 id:'text_chat', adapter:'openai_chat', label:'对话', parameters:[{name:'prompt',label:'提示词',type:'text',required:true}], inputs:[], rules:[]
}]}
const offering = {offering_id:'offering', model_id:'test-model', display_name:'测试模型', credential_scope:'channel:xiaoxiao', status:'published'}
const config = {offering_id:'offering', upstream_model_id:'test-model', model_type:video ? 'video' : 'text', status:'published', revision:1,
 template, public_description:'测试说明', request_protocol:video ? 'openai_videos' : 'openai_chat', supports_markup_edit:true,
 pricing_rule:{unit:'token',per_1000000_input:'1',per_1000000_output:'2'},
 xiaoxiao_price_policy:{mode:'fixed', markup_percent:'10', can_set_markup:true, can_apply_markup:true, cost_reference:{unit:'token',per_1000000_input:'99',per_1000000_output:'100'}}}
const state = {api:{modelConfiguration:async()=>config, capabilityPresets:async()=>({items:template.capabilities}),
 upstreamChannels:async()=>({items:[{id:'xiaoxiao',name:'笑笑',credential_scope:'channel:xiaoxiao'}]})}}
const page = ref()
createApp({render:()=>h(ConfigProvider, {componentSize:'small'}, {default:()=>h('div', {style:'height:100vh;overflow:auto'}, [
 h(Dialog, {open:true,busy:false,title:'模型配置'}, {default:()=>h(Page, {ref:page,state, modelId:'offering', modelType:video ? 'video' : 'text', offering, blocker:'', upstreamDescription:'上游原始说明'}), footer:()=>h('div',[h('span',{'data-testid':'footer-price'},page.value?.priceSummary),h('button',{disabled:!page.value?.canSave,onClick:()=>page.value?.save()},'保存配置')])})
])})}).use(Antd).mount('#app')
`
const server = await createServer({ configFile:false, root, server:{host:'127.0.0.1', port:0}, plugins:[vue(), {
 name:'model-page-fixture',
 resolveId(id) { if (id === '/model-page-fixture.js') return '\0model-page-fixture' },
 load(id) { if (id === '\0model-page-fixture') return fixture },
 configureServer(server) {
   server.middlewares.use((req, res, next) => {
     if (req.url?.split('?')[0] === '/model-page-test') { res.setHeader('Content-Type','text/html'); res.end('<div id="app"></div><script type="module" src="/model-page-fixture.js"></script>') }
     else next()
   })
 }
}] })
await server.listen()
const browser = await chromium.launch({ executablePath:process.env.CHROME_BIN, headless:true })
try {
 for (const width of [1280, 390]) for (const theme of ['light', 'dark']) {
   const page = await browser.newPage({viewport:{width,height:800}, colorScheme:theme, reducedMotion:'reduce'})
   const errors = []
   page.on('pageerror', error => errors.push(error.message))
   await page.goto(server.resolvedUrls.local[0] + 'model-page-test')
   await page.evaluate(theme => {
     document.documentElement.dataset.workspaceGlass = ''
     document.documentElement.dataset.theme = theme
   }, theme)
    await page.getByRole('tab', {name:'说明'}).waitFor({timeout:10000}).catch(async error => { throw new Error(errors.join(' | ') || error.message) })
    const modal = page.getByRole('dialog', {name:'模型配置'})
    await page.getByRole('tab', {name:'价格配置'}).click()
    const markupField = modal.getByLabel('加价百分比', {exact:true})
    const unitField = modal.getByLabel('计费单位', {exact:true})
    const tableHeading = modal.getByRole('columnheader', {name:'上游参考价（元 / 百万 Token）'})
    await tableHeading.waitFor()
    const markupBox = await markupField.boundingBox()
    const unitBox = await unitField.boundingBox()
    const tableBox = await tableHeading.boundingBox()
    assert.ok(markupBox && unitBox && tableBox && markupBox.y + markupBox.height < unitBox.y && unitBox.y < tableBox.y,
      'markup sits above the billing unit and price table')
    async function expectMarkupGap() {
      const gap = await markupField.evaluate(el => {
        const item = el.closest('.ant-form-item')
        return item.nextElementSibling.getBoundingClientRect().top - item.getBoundingClientRect().bottom
      })
      assert.ok(Math.abs(gap - 14) <= 1, `pricing rows should only have the 14 px grid gap; got ${gap}`)
    }
    await expectMarkupGap()
    assert.ok(markupBox.x >= 0 && markupBox.x + markupBox.width <= width, 'markup stays inside the viewport')
    const originalMarkup = await markupField.inputValue()
    await markupField.fill('-1')
    assert.ok(await markupField.evaluate(el => el.closest('.ant-input-affix-wrapper')?.classList.contains('ant-input-affix-wrapper-status-error')), 'invalid markup still shows its error state')
    await expectMarkupGap()
    await markupField.fill(originalMarkup)
    if (process.env.MODEL_MARKUP_LAYOUT_ONLY === '1') {
      assert.deepEqual(errors, [])
      await page.close()
      continue
    }
    await page.getByRole('tab', {name:'说明'}).click()
    const body = modal.locator('.ant-modal-body')
   await page.waitForTimeout(300)
   const box = await page.locator('.ant-modal:visible').first().boundingBox()
   assert.ok(box && (width < 900 ? box.width >= width - 36 : Math.abs(box.width - width * .7) < 4), 'responsive dialog width')
   assert.equal(await page.getByRole('button', {name:'查看描述'}).count(), 0)
   assert.equal(await page.getByText('上游原始说明', {exact:true}).count(), 0)
   assert.equal(await page.getByLabel('平台下游说明').inputValue(), '测试说明')
   const sectionBackground = selector => page.locator(selector).evaluate(el => getComputedStyle(el).backgroundColor)
   const contentBackground = await sectionBackground('#model-description')
   await page.getByRole('tab', {name:'模型配置'}).click()
   const contextTag = await page.locator('#model-capabilities .model-context .ant-tag').first().boundingBox()
   const contextTags = page.locator('#model-capabilities .model-context .ant-tag')
   assert.equal(await contextTags.locator('.anticon').count(), await contextTags.count(), 'each model label has an icon')
   const configSurface = await page.locator('#model-capabilities .common-config').boundingBox()
   assert.ok(contextTag && configSurface && Math.abs(contextTag.x - configSurface.x) <= 2, 'model labels align with the configuration surface')
   const configMaterial = await page.locator('#model-capabilities .common-config').evaluate(el => {
     const style = getComputedStyle(el)
     return { image: style.backgroundImage, shadow: style.boxShadow, background: style.backgroundColor }
   })
   assert.deepEqual(configMaterial, { image:'none', shadow:'none', background:'rgba(0, 0, 0, 0)' }, 'configuration has no nested glass surface')
   const section = await page.locator('#model-capabilities').evaluate(el => ({
     top: el.getBoundingClientRect().top,
     inset: parseFloat(getComputedStyle(el).paddingTop) + parseFloat(getComputedStyle(el).borderTopWidth),
   }))
   assert.ok(Math.abs(contextTag.y - section.top - section.inset) <= 2, 'model labels start at the section content top')
   assert.equal(await sectionBackground('#model-capabilities'), contentBackground, 'configuration uses the same surface')
   assert.equal(await page.getByLabel('启用提示词').count(), 0, 'default prompt has no configuration switch')
   assert.equal(await page.getByText('平台字段映射', {exact:true}).count(), 0)
   assert.equal(await page.getByLabel('字段与接口映射').count(), 0)
   await body.evaluate(el => { el.scrollTop = 0 })
   const bodyBox = await body.boundingBox()
   await page.mouse.move(bodyBox.x + 5, bodyBox.y + 100)
   await page.mouse.wheel(0, 500)
   await page.waitForTimeout(200)
   const scrollState = await body.evaluate(el => ({ top: el.scrollTop, overflow: el.scrollHeight > el.clientHeight + 1 }))
   assert.ok(!scrollState.overflow || scrollState.top > 0, 'overflowing modal body scrolls')
   await page.getByRole('tab', {name:'价格配置'}).click()
   assert.equal(await sectionBackground('#model-pricing'), contentBackground, 'pricing uses the same surface')
   await page.getByRole('columnheader', {name:'上游价格（元 / 百万 Token）'}).waitFor()
   await page.getByRole('columnheader', {name:'预估售价（积分 / 百万 Token）'}).waitFor()
   assert.equal(await page.getByText('对账规则', {exact:true}).count(), 0)
   assert.equal(await page.getByRole('button', {name:'查看订单核账'}).count(), 0)
   assert.equal(await page.getByLabel('上游价格（元） · 每百万输入 Token', {exact:true}).inputValue(), '', 'upstream price is not copied')
   assert.equal(await page.getByLabel('上游价格（元） · 每百万输出 Token', {exact:true}).inputValue(), '', 'upstream price is not copied')
   await page.getByLabel('上游价格（元） · 每百万输入 Token', {exact:true}).fill('1')
   await page.getByLabel('上游价格（元） · 每百万输出 Token', {exact:true}).fill('2')
   await page.getByLabel('加价百分比', {exact:true}).fill('10')
   await page.getByTestId('footer-price').getByText(/1\.1/).waitFor()
   await page.locator('.token-prices').getByText('1.1', {exact:true}).waitFor()
   await page.locator('.token-prices').getByText('2.2', {exact:true}).waitFor()
   await page.getByText('单独配置缓存价格', {exact:true}).click()
   await page.getByRole('columnheader', {name:'上游价格（元 / 千 Token）'}).waitFor()
   assert.equal(await page.getByLabel('上游价格（元） · 每千未缓存输入 Token', {exact:true}).inputValue(), '0.001')
   await page.getByText('单独配置缓存价格', {exact:true}).click()
   assert.equal(await page.getByLabel('上游价格（元） · 每百万输入 Token', {exact:true}).inputValue(), '1')
   await page.getByText('平台固定价格', {exact:true}).click()
   await page.locator('.price-editor .ant-select').first().click()
   await page.getByText('按次', {exact:true}).click()
   await page.getByLabel('平台价格（积分） · 每次', {exact:true}).fill('2.5')
   assert.equal(await page.getByRole('button', {name:'保存配置'}).isDisabled(), false)
   await page.getByRole('tab', {name:'配置测试'}).click()
   assert.match(await page.getByTestId('footer-price').textContent(), /2\.5 积分/, 'price summary stays visible across tabs')
   assert.equal(await sectionBackground('.operations-section:has(.operator-test)'), contentBackground, 'test uses the same surface')
   await page.getByRole('button', {name:'开始测试'}).waitFor()
   assert.equal(await page.getByText('使用当前配置测试渠道连通性。开始测试会发起真实请求，可能产生费用。', {exact:true}).count(), 0)
   assert.equal(await page.getByText('本次仅测试进入表单时的配置，不会保存配置或改变上架状态。', {exact:true}).count(), 0)
   assert.equal(await page.getByText('开始测试会发起真实上游请求，可能产生计费，不改变模型上架状态。', {exact:true}).count(), 0)
   assert.equal(await page.locator('.ant-modal:visible').count(), 1, 'test stays in editor')
   assert.ok(await body.evaluate(el => ![...el.querySelectorAll('.editor-scroll')].some(e => getComputedStyle(e).overflowY === 'auto' || getComputedStyle(e).overflowY === 'scroll')), 'no nested editor scroll')
   assert.ok(await page.getByRole('button', {name:'保存配置'}).isVisible(), 'footer visible')
   assert.ok(await modal.evaluate(el => el.scrollHeight <= el.clientHeight + 1), 'no outer modal scroll')
   assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth <= innerWidth), 'no horizontal overflow')
   assert.deepEqual(errors, [])
   await page.close()
 }
  if (process.env.MODEL_MARKUP_LAYOUT_ONLY !== '1') {
  const videoPage = await browser.newPage({viewport:{width:1280,height:800}})
 await videoPage.goto(server.resolvedUrls.local[0] + 'model-page-test?video')
 await videoPage.getByRole('tab',{name:'模型配置'}).click()
 await videoPage.getByLabel('尺寸选项').waitFor()
 await videoPage.getByText('高级设置', {exact:true}).click()
 assert.equal(await videoPage.getByText('添加组合规则', {exact:true}).count(), 0)
 assert.equal(await videoPage.getByText('组合规则', {exact:true}).count(), 0)
 await videoPage.getByLabel('启用时长（秒）').click()
 const durationSuggestions = videoPage.getByLabel('时长（秒）常用选项')
 await durationSuggestions.locator('summary').click()
 await durationSuggestions.getByRole('button', {name:'＋ 6 秒'}).click()
 assert.equal(await durationSuggestions.getByRole('button', {name:'6 秒', exact:true}).isDisabled(), true, 'selected duration remains visible as a reference')
 assert.ok((await videoPage.getByLabel('时长（秒）选项').textContent()).includes('6 秒'))
 assert.equal(await videoPage.getByText('此模型已上架。保存适用的配置或售价后，已有请求仍使用原配置；目录声明不代表已验证。',{exact:true}).count(),0)
 const option = videoPage.getByLabel('尺寸选项')
 const box = await option.boundingBox()
 assert.ok(box && box.width <= 281, 'option selector stays compact')
 await option.locator('.ant-select-selector').click()
 await videoPage.keyboard.type('1536x1024')
 await videoPage.keyboard.press('Enter')
 await option.getByText('1536x1024', {exact:true}).waitFor()
 await option.locator('.ant-select-selection-item-remove').first().click()
 assert.equal(await option.locator('.ant-select-selection-item').count(),1)
  await videoPage.close()
  }
} finally { await browser.close(); await server.close() }
