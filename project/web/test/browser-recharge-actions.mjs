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
import Page from '/src/modules/wallet/PointsPurchase.vue'
const params = new URL(location.href).searchParams
const dark = params.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass','')
document.documentElement.setAttribute('data-theme',dark ? 'dark' : 'light')
const manual = {id:'1',source:'manual',status:'credited',points:'100',created_at:'2026-12-24T00:00:00Z'}
const wechat = {id:'2',source:'wechat',status:'pending',points:'20',created_at:'2026-12-24T00:00:00Z',expires_at:'2099-01-01T00:00:00Z'}
const state = reactive({currentTab:'我的充值记录',paymentEnabled:params.get('mode') !== 'disabled',
  formatPoints: v => v, api:{async rechargeHistory() {return {items:params.get('mode') === 'manual' ? [manual] : [manual,wechat]}}}})
createApp({render:() => h(ConfigProvider,{componentSize:'small',theme:{algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm}},()=>h(Page,{state}))}).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({root,configFile:false,envFile:false,logLevel:'error',plugins:[vue(),{
    name:'recharge-fixture',configureServer(server) {
      server.middlewares.use((req,res,next)=>{
        if(req.url?.split('?')[0] !== '/recharge-test') return next()
        res.setHeader('Content-Type','text/html; charset=utf-8')
        res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><main class="pro-content"><div id="app"></div></main><script type="module" src="/recharge-fixture.js"></script></html>')
      })
    },resolveId(id){if(id === '/recharge-fixture.js') return id},load(id){if(id === '/recharge-fixture.js') return fixture}
  }],server:{host:'127.0.0.1',port:0,hmr:false}})
  await server.listen()
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  for (const width of [1280,390]) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
    for (const theme of ['light','dark']) for (const mode of ['manual','disabled','mixed']) {
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/recharge-test?theme=${theme}&mode=${mode}`)
      await page.getByText('人工充值',{exact:true}).waitFor()
      const sourceFits = await page.locator('.recharge-source').evaluateAll(elements => elements.every(element => {
        const label = element.lastElementChild.getBoundingClientRect()
        return getComputedStyle(element).whiteSpace === 'nowrap' && label.right <= element.closest('td').getBoundingClientRect().right
      }))
      assert.ok(sourceFits, 'recharge source labels fit inside their cells')
      if (mode !== 'manual') {
        await page.getByText('微信支付',{exact:true}).waitFor()
        assert.ok(await page.locator('.anticon-wechat').count() > 0)
      }
      assert.ok(await page.locator('.anticon-user').count() > 0)
      if(mode === 'mixed') {
        await page.locator('th').filter({hasText:'操作'}).waitFor()
        await page.getByRole('button',{name:'继续支付'}).waitFor()
      } else {
        assert.equal(await page.locator('th').filter({hasText:'操作'}).count(),0)
      }
      await page.waitForFunction(() => document.documentElement.scrollWidth <= innerWidth, null, { timeout: 3000 })
    }
    await page.close()
  }
  console.log('Recharge actions verified at 1280/390, light/dark.')
} finally {await browser?.close(); await server?.close()}
