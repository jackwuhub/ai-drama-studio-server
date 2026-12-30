import { assertReadableSelectPopup } from './select-popup-assertions.mjs'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h, reactive } from 'vue'
import Antd, { ConfigProvider, Select, theme } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import Page from '/src/modules/user-generations/index.vue'
const dark = new URL(location.href).searchParams.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass','')
document.documentElement.setAttribute('data-theme',dark ? 'dark' : 'light')
const state = reactive({
  generationType:'',generationStatus:'',generationDownloadable:false,generationUnfinished:false,
  generations:[
    {id:'image',model:'gpt-image-2',type:'image',status:'succeeded',created_at:'2026-12-29 03:07:12',updated_at:'2026-12-29 03:07:29',media_summary:{requested_image_size:'65536x65536',requested_aspect_ratio:'21:9',requested_image_count:30}},
    {id:'video',model:'seedance2.0-cn',type:'video',status:'running',created_at:'2026-12-29 03:01:15',updated_at:'2026-12-29 03:02:08',media_summary:{requested_resolution:'1080p',requested_aspect_ratio:'16:9',requested_seconds:10}},
    {id:'old',model:'old-model',type:'image',status:'failed',created_at:'2026-12-28 03:01:15',updated_at:'2026-12-28 03:02:08'}
  ],busy:false,
  selectGenerationStatus(v){state.generationStatus=v;state.generationDownloadable=false;state.generationUnfinished=false},
  selectGenerationDownloadable(v){state.generationDownloadable=v;state.generationUnfinished=false},
  selectGenerationUnfinished(v){state.generationUnfinished=v;state.generationDownloadable=false},
  selectGenerationType(v){state.generationType=v},
  formatTime(v){return v},publicText(v){return v},formatPoints(v){return v ?? '0'},
  selectedGeneration: new URL(location.href).searchParams.has('expiry') ? {
    id:'video-fixture',model:'fixture',type:'video',status:'succeeded',delivery_status:'delivered',download_available:true,result_state:'available',
    created_at:new Date().toISOString(),updated_at:new Date().toISOString(),result_expires_at:new Date(Date.now()+120000).toISOString()
  } : null,
})
createApp({render:()=>h(ConfigProvider,{componentSize:'small',theme:{algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm}},()=>h('div',[h(Page,{state}),h(Select,{class:'long-select',dropdownMatchSelectWidth:false,options:[{value:'long',label:'超长选项文字用于检查窄屏换行和完整显示'.repeat(12)}]})]))}).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({root,configFile:false,envFile:false,logLevel:'error',plugins:[vue(),{
    name:'task-filter-fixture',configureServer(server) {
      server.middlewares.use((req,res,next)=>{
        if(req.url?.split('?')[0] !== '/filter-test') return next()
        res.setHeader('Content-Type','text/html; charset=utf-8')
        res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><main class="pro-content"><div id="app"></div></main><script type="module" src="/filter-fixture.js"></script></html>')
      })
    },resolveId(id){if(id === '/filter-fixture.js') return id},load(id){if(id === '/filter-fixture.js') return fixture}
  }],server:{host:'127.0.0.1',port:0,hmr:false}})
  await server.listen()
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  for (const width of [1280,390]) for (const theme of ['light','dark']) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/filter-test?theme=${theme}`)
    await page.getByText('任务类型',{exact:true}).waitFor()
    await page.getByRole('columnheader',{name:'生成参数'}).waitFor()
    const summary = page.getByText('65536 × 65536 · 21:9 · 30 张',{exact:true})
    await summary.waitFor()
    assert.equal(await summary.getAttribute('title'),'65536 × 65536 · 21:9 · 30 张')
    assert.equal(await summary.evaluate(el=>getComputedStyle(el).textOverflow),'ellipsis')
    await page.getByText('1080p · 16:9 · 10 秒',{exact:true}).waitFor()
    assert.equal(await page.locator('.task-filters').count(),0)
    await page.locator('.ant-select').filter({has:page.locator('#generation-status-filter')}).click()
    await assertReadableSelectPopup(page)
    await page.getByText('可下载',{exact:true}).click()
    await page.locator('.ant-select').filter({has:page.locator('#generation-status-filter')}).click()
    await page.getByText('未完成',{exact:true}).click()
    await page.locator('.ant-select').filter({has:page.locator('#generation-type-filter')}).click()
    await page.locator('.ant-select-item-option').getByText('图片',{exact:true}).click()
    assert.equal(await page.locator('.ant-select-selection-item').count(),2)
    await page.waitForFunction(()=>document.documentElement.scrollWidth <= innerWidth)
    await page.locator('.long-select').click()
    await assertReadableSelectPopup(page)
    await page.keyboard.press('Escape')
    await page.clock.install()
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/filter-test?theme=${theme}&expiry=1`)
    const result = page.getByRole('dialog').filter({hasText:'任务详情'})
    await result.getByText(/剩余 \d+ 分 \d+ 秒/).waitFor()
    await result.getByRole('button',{name:'下载结果'}).waitFor()
    await page.clock.fastForward(121000)
    await result.getByText('结果已超过下载有效期，无法预览或下载。').waitFor()
    assert.equal(await result.getByRole('button',{name:'下载结果'}).count(),0)
    await page.close()
  }
  console.log('Task filters and download deadline verified at 1280/390, light/dark.')
} finally { await browser?.close(); await server?.close() }
