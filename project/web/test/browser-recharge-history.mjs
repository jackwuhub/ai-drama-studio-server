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
const manual = {id:'manual-1',source:'manual_recharge',username:'manual-user',points:'100',created_at:'2026-12-24T00:00:00Z'}
const order = {id:'wechat-1',username:'wechat-user',points:20,priceFen:2020,packageName:'20积分',status:'paid',createdAt:'2026-12-25T00:00:00Z',refundableFen:2020,canRefund:true}
const state = reactive({
  paymentEnabled:params.get('mode') === 'enabled',paymentHistoryAvailable:true,
  rechargeFilters:{username:'',from:'',to:'',source:''},rechargeSubmittedFilters:{},rechargeRows:[manual],busy:false,
  async applyRechargeFilters() {this.rechargeSubmittedFilters = {}},
  async paymentApi() {return {async adminPaymentOrders() {
    if (params.get('mode') === 'error') throw Error('读取失败')
    return {items:[order]}
  },async adminPaymentOrder() {return order}}},
  api:{async adminRechargeSummary() {return {points:'120',paid_amount:'20.20'}}},
  formatPoints:v=>String(v),formatTime:v=>v,explain:e=>e.message
})
createApp({render:()=>h(ConfigProvider,{componentSize:'small',theme:{algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm}},()=>h(Page,{state}))}).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({root,configFile:false,envFile:false,logLevel:'error',plugins:[vue(),{
    name:'recharge-history-fixture',configureServer(server) {
      server.middlewares.use((req,res,next)=>{
        if(req.url?.split('?')[0] !== '/recharge-test') return next()
        res.setHeader('Content-Type','text/html; charset=utf-8')
        res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><main class="pro-content"><div id="app"></div></main><script type="module" src="/recharge-fixture.js"></script></html>')
      })
    },resolveId(id){if(id === '/recharge-fixture.js') return id},load(id){if(id === '/recharge-fixture.js') return fixture}
  }],server:{host:'127.0.0.1',port:0,hmr:false}})
  await server.listen()
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  for (const width of [1280,390]) for (const theme of ['light','dark']) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
    for (const mode of ['disabled','enabled','error']) {
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/recharge-test?theme=${theme}&mode=${mode}`)
      await page.getByText('人工充值',{exact:true}).first().waitFor()
      const sources = await page.locator('.recharge-source').evaluateAll(elements => elements.map(element => {
        const icon = element.querySelector('.anticon').getBoundingClientRect()
        const label = element.lastElementChild.getBoundingClientRect()
        const cell = element.closest('td').getBoundingClientRect()
        return { iconTop: icon.top, iconBottom: icon.bottom, labelTop: label.top, labelBottom: label.bottom,
          labelRight: label.right, cellRight: cell.right, whiteSpace: getComputedStyle(element).whiteSpace }
      }))
      assert.ok(sources.length > 0)
      for (const source of sources) {
        assert.equal(source.whiteSpace, 'nowrap')
        assert.ok(source.iconTop < source.labelBottom && source.iconBottom > source.labelTop, 'icon and label share a line')
        assert.ok(source.labelRight <= source.cellRight, 'label fits inside the source cell')
      }
      if (mode === 'error') await page.getByText('微信支付订单加载失败').waitFor()
      else {
        await page.getByText('微信支付',{exact:true}).first().waitFor()
        assert.ok(await page.locator('.anticon-wechat').count() > 0)
        const refund = page.getByRole('button',{name:'退款'}).first()
        if (mode === 'disabled') assert.ok(await refund.isDisabled())
        else assert.ok(await refund.isEnabled())
      }
      await page.waitForFunction(() => document.documentElement.scrollWidth <= innerWidth)
    }
    await page.close()
  }
  console.log('Recharge history verified at 1280/390, light/dark, enabled/disabled/error.')
} finally { await browser?.close(); await server?.close() }
