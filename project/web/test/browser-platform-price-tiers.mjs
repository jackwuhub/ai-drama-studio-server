// PLAYWRIGHT_MODULE=/path/to/playwright CHROME_BIN=/path/to/chrome node test/browser-platform-price-tiers.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h, ref } from 'vue'
import Antd from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import PlatformPriceEditor from '/src/modules/model-diagnostics/PlatformPriceEditor.vue'
const rule = ref({unit:'second',per_second:''})
const capabilities = [{id:'video_generation', adapter:'aicost_video', inputs:[{name:'reference_videos'}], parameters:[
 {name:'resolution',type:'enum',options:['720p','1080p']},
 {name:'duration_seconds',type:'integer',allowed_values:[5,10]},
 {name:'quality',type:'enum',options:['standard','high']}
], rules:[{type:'allowed_pairs',fields:['resolution','duration_seconds'],pairs:[['720p','5'],['1080p','10']]}]}]
createApp({render:()=>h('div', {style:'padding:24px'}, [
 h(PlatformPriceEditor,{modelType:'video',mode:'follow',rule:rule.value,markup:'10',active:true,capabilities,disabled:false,
 'onUpdate:rule':v=>rule.value=v,onSuggest:v=>rule.value=v}),
 h('pre',{id:'result'},JSON.stringify(rule.value))
])}).use(Antd).mount('#app')
`
const server = await createServer({configFile:false,root,server:{host:'127.0.0.1',port:0},plugins:[vue(),{
 name:'price-tiers-fixture',
 resolveId(id){if(id==='/price-tiers-fixture.js') return '\0price-tiers-fixture'},
 load(id){if(id==='\0price-tiers-fixture') return fixture},
 configureServer(server){server.middlewares.use((req,res,next)=>{
   if(req.url==='/price-tiers-test'){res.setHeader('Content-Type','text/html');res.end('<div id="app"></div><script type="module" src="/price-tiers-fixture.js"></script>')}
   else next()
 })}
}]})
await server.listen()

const browser = await chromium.launch({executablePath:process.env.CHROME_BIN,headless:true})
try {
 const page = await browser.newPage({viewport:{width:1280,height:800}})
 const errors=[]
 page.on('pageerror',e=>errors.push(e.message))
 page.setDefaultTimeout(10000)
 await page.goto(server.resolvedUrls.local[0]+'price-tiers-test',{waitUntil:'domcontentloaded',timeout:15000})
 const panels = page.locator('.addition-details')
 assert.equal(await panels.count(),2,'only supported parameters have disclosures')
 assert.equal(await page.locator('.addition-details[open]').count(),0,'all parameters start collapsed')
 for (const panel of await panels.all()) await panel.locator('summary').click()
 await panels.first().locator('summary').click()
 assert.equal(await page.locator('.addition-details[open]').count(),1,'closing one leaves the other open')
 await panels.first().locator('summary').click()

 assert.equal(await page.locator('.ant-table').count(),1,'option dimensions are shown without enumerating duration seconds')
 for (const width of [1280, 390]) {
   await page.setViewportSize({width,height:800})
   const columns=await page.locator('.addition-table').evaluateAll(tables=>tables.map(table=>{
     const head=table.querySelectorAll('th')[1].getBoundingClientRect()
     const input=table.querySelector('input').getBoundingClientRect()
     return {left:head.left-table.getBoundingClientRect().left,inputLeft:input.left-table.getBoundingClientRect().left,width:input.width}
   }))
   for (const col of columns) {
     assert.ok(Math.abs(col.left-columns[0].left)<=1,'price columns align across tables')
     assert.ok(Math.abs(col.inputLeft-columns[0].inputLeft)<=1,'inputs align across tables')
     assert.ok(col.width<=141,'price input stays compact')
   }
 }
 await page.setViewportSize({width:1280,height:800})
 assert.equal(await page.getByLabel('选择附加参数类型').count(),0)
 assert.equal(await page.getByLabel('resolution 720p 附加价格').inputValue(),'0')
 assert.equal(await page.locator('#reference-second-rate').inputValue(),'0')
 await page.getByLabel('上游价格（元） · 每秒',{exact:true}).fill('0.1')
 await page.getByLabel('resolution 720p 附加价格').fill('0.02')
 await page.getByLabel('resolution 1080p 附加价格').fill('0.05')
 await page.locator('#reference-second-rate').fill('0.01')
 let result=JSON.parse(await page.locator('#result').innerText())
 assert.deepEqual(result.additive_prices.dimensions.map(d=>d.field),['resolution','reference_video_seconds'])
 assert.equal(result.additive_prices.dimensions[0].rates['1080p'],'0.05')
 assert.equal(result.additive_prices.dimensions[1].rate,'0.01')
 assert.match(await page.locator('.addition-summary').innerText(),/最低 0.132，最高 1.485/)
 assert.deepEqual(errors,[])
} catch(error) { console.error(error); throw error } finally {await browser.close();await server.close()}
