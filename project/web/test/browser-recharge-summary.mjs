import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h, reactive } from 'vue'
import Antd, { ConfigProvider, theme } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import Page from '/src/modules/recharges/index.vue'
const params = new URL(location.href).searchParams
const dark = params.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass','')
document.documentElement.setAttribute('data-theme',dark ? 'dark' : 'light')
const state = reactive({rechargeRows:[], rechargeSubmittedFilters:{}, rechargeFilters:{username:'',from:'',to:''},
  paymentHistoryAvailable:false, formatPoints:v=>v, explain:()=> '统计失败',
  async applyRechargeFilters() {this.rechargeSubmittedFilters = {}},
  api:{async adminRechargeSummary() {
    if(params.get('error')) throw Error('test')
    return {points:'431',paid_amount:'20.22'}
  }} })
createApp({render:()=>h(ConfigProvider,{componentSize:'small',theme:{algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm}},()=>h(Page,{state}))}).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({root,configFile:false,envFile:false,logLevel:'error',plugins:[vue(),{
    name:'summary-fixture',configureServer(server) {
      server.middlewares.use((req,res,next)=>{
        if(req.url?.split('?')[0] !== '/summary-test') return next()
        res.setHeader('Content-Type','text/html; charset=utf-8')
        res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><main class="pro-content"><div id="app"></div></main><script type="module" src="/summary-fixture.js"></script></html>')
      })
    },resolveId(id){if(id === '/summary-fixture.js') return id},load(id){if(id === '/summary-fixture.js') return fixture}
  }],server:{host:'127.0.0.1',port:0,hmr:false}})
  await server.listen()
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  for(const width of [1280,390]) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
    for(const appearance of ['light','dark']) {
      const url = `http://127.0.0.1:${server.httpServer.address().port}/summary-test?theme=${appearance}`
      await page.goto(url)
      await page.getByText('¥20.22',{exact:true}).waitFor()
      const boxes = await page.locator('.recharge-summary .ant-statistic').evaluateAll(els=>els.map(el=>({top:el.getBoundingClientRect().top})))
      assert.equal(boxes.length,2)
      assert.equal(boxes[0].top,boxes[1].top, 'metrics stay on one line')
      await page.goto(url+'&error=1')
      await page.getByText('充值汇总暂不可用').waitFor()
    }
    await page.close()
  }
  console.log('Compact recharge summary verified at 1280/390 in both themes.')
} finally {await browser?.close(); await server?.close()}
