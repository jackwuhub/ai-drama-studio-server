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
import Page from '/src/modules/api-keys/index.vue'
const dark = new URL(location.href).searchParams.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass', '')
document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
const state = reactive({
  keys:[{key_id:'test', alias:'TEST', prefix:'sk-ABCDEFGHIJKL', status:'active', expires_at:null,
    created_at:'2026-12-23T11:45:09Z', consumed_points:'20.351763', points_limit:null,
    consumed_this_month:'20.351763', reserved_points:'0.000000', model_access_mode:'all'}],
  models:[], selectedModels:[], profile:{id:'user'}, formatTime:()=> '2026-12-23 11:45:09',
  formatPoints:v=>v, busy:false, keyUsage:[],
  api:{keySecret:async()=>({secret:'fixture-only-key'}), keyModels:async()=>({allowed_offering_ids:[],model_access_mode:'all'}), hasSession:()=>true},
  viewKey(key) { state.selectedKey = key }, closeKey() { state.selectedKey = null },
})
window.useLimitedKey = () => { state.keys[0].points_limit = '20.000000' }
createApp({render: () => h(ConfigProvider, {componentSize:'small', theme:{algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm}}, () => h(Page,{state}))}).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({ root, configFile:false, envFile:false, logLevel:'error',
    plugins:[vue(), {name:'notice-fixture', configureServer(server) {
      server.middlewares.use((req,res,next) => {
        if (req.url?.split('?')[0] !== '/notice-test') return next()
        res.setHeader('Content-Type','text/html; charset=utf-8')
        res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app" class="pro-content" style="width:100%;min-width:0"></main><script type="module" src="/notice-fixture.js"></script></html>')
      })
    }, resolveId(id) {if (id === '/notice-fixture.js') return id}, load(id) {if (id === '/notice-fixture.js') return fixture} }],
    server:{host:'127.0.0.1',port:0,hmr:false} })
  await server.listen()
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  for (const width of [2500, 1280, 390]) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
    page.setDefaultTimeout(6000)
    page.on('pageerror', error => console.error(error.message))
    page.on('console', message => { if (message.type() === 'error') console.error(message.text().slice(0,300)) })
    for (const appearance of ['light','dark']) {
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/notice-test?theme=${appearance}`)
      const table = page.locator('.ant-table').first()
      await table.locator('tbody tr.ant-table-row').first().waitFor()
      const cells = await table.locator('thead th').evaluateAll(nodes => Object.fromEntries(nodes.map(n => [n.textContent.trim(), n.getBoundingClientRect().width])))
      {
        assert.ok(cells['API Key'] <= 195, JSON.stringify(cells))
        assert.ok(cells['操作'] <= 200, JSON.stringify(cells))
      }
      await page.getByRole('button', {name:'显示完整密钥'}).waitFor()
      const keyRow = await table.locator('.key-list-actions').evaluate(n => {
        const code = n.querySelector('code').getBoundingClientRect()
        const button = n.querySelector('button').getBoundingClientRect()
        const actions = n.closest('tr').querySelector('.key-row-actions').getBoundingClientRect()
        const cell = n.closest('tr').querySelector('td:last-child').getBoundingClientRect()
        return {codeTop:code.top, buttonTop:button.top, actionsRight:actions.right, cellRight:cell.right}
      })
      assert.ok(Math.abs(keyRow.codeTop - keyRow.buttonTop) < 8, JSON.stringify(keyRow))
      assert.ok(keyRow.actionsRight <= keyRow.cellRight + 1, JSON.stringify(keyRow))
      if (width >= 1280) {
        const scroll = await table.locator('.ant-table-content').evaluate(n => ({client:n.clientWidth, scroll:n.scrollWidth}))
        assert.ok(scroll.scroll <= scroll.client + 2, JSON.stringify(scroll))
      }
      const time = await table.locator('tbody tr.ant-table-row td').first().evaluate(n => ({client:n.clientWidth, scroll:n.scrollWidth}))
      assert.ok(time.scroll <= time.client + 1)
      const overflow = await page.evaluate(() => ({width:innerWidth, scroll:document.documentElement.scrollWidth,
        elements:[...document.querySelectorAll('*')].filter(n => n.getBoundingClientRect().right > innerWidth + 1)
          .slice(0,8).map(n => [n.tagName, n.className?.toString().slice(0,90), Math.round(n.getBoundingClientRect().right)])}))
       assert.ok(overflow.scroll <= overflow.width, JSON.stringify(overflow))
       await page.evaluate(() => window.useLimitedKey())
       await page.getByRole('button', {name:'查看 Key 详情'}).click()
       const drawer = page.locator('.ant-drawer-content').filter({ hasText: '剩余可用（扣除预占）' })
       await drawer.getByText('0.000000', {exact:true}).last().waitFor()
       const balances = await drawer.locator('.ant-descriptions-item-label').evaluateAll(nodes => Object.fromEntries(nodes.map(node => [
         node.textContent?.trim(), (node.querySelector('.ant-descriptions-item-content') ?? node.nextElementSibling)?.textContent?.trim(),
       ])))
       assert.equal(balances['累计限额'], '20.000000')
       assert.equal(balances['已消耗'], '20.351763')
       assert.equal(balances['剩余可用（扣除预占）'], '0.000000')
    }
    await page.close()
  }
  console.log('API Key column width passed at 2500/1280/390, light/dark.')
} finally { await browser?.close(); await server?.close() }
