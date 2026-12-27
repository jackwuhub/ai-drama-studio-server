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
import Page from '/src/modules/model-diagnostics/index.vue'
const dark = new URL(location.href).searchParams.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass', '')
document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
const state = reactive({
  upstreamConfiguredExits: ['xiaoxiao'], upstreamSnapshot: {id:'snapshot', source_scope:'channel:xiaoxiao'},
  upstreamOfferings: [{offering_id:'offer-1', model_id:'test-model', public_model_id:'test-public',
    display_name:'测试模型', call_name:'test-model', status:'published', capability:'text',
    credential_scope:'channel:xiaoxiao', public_description:'模型说明'}],
  upstreamCatalog: {}, upstreamHasPrimary: false, modelCatalogWarnings: [],
  api: {async upstreamChannels() {return {items:[]}}}
})
createApp({render: () => h(ConfigProvider, {componentSize:'small', theme:{algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm}}, () => h(Page,{state}))}).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({ root, configFile:false, envFile:false, logLevel:'error',
    plugins:[vue(), {name:'notice-fixture', configureServer(server) {
      server.middlewares.use((req,res,next) => {
        if (req.url?.split('?')[0] !== '/notice-test') return next()
        res.setHeader('Content-Type','text/html; charset=utf-8')
        res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/notice-fixture.js"></script></html>')
      })
    }, resolveId(id) {if (id === '/notice-fixture.js') return id}, load(id) {if (id === '/notice-fixture.js') return fixture} }],
    server:{host:'127.0.0.1',port:0,hmr:false} })
  await server.listen()
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  for (const width of [2500, 1280, 390]) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
    for (const appearance of ['light','dark']) {
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/notice-test?theme=${appearance}`)
      const group = page.getByRole('group', {name:'测试模型 操作'})
      await group.waitFor()
      const cell = group.locator('..')
      const box = await cell.boundingBox()
      assert.ok(box && box.width >= 100 && box.width <= 145, `操作列宽度 ${box?.width}，视口 ${width}`)
      for (const button of await group.getByRole('button').all()) {
        const bounds = await button.boundingBox()
        assert.ok(bounds && bounds.x >= box.x && bounds.x + bounds.width <= box.x + box.width + 1)
      }
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    }
    await page.close()
  }
  console.log('Model action column width passed at 2500/1280/390, light/dark.')
} finally { await browser?.close(); await server?.close() }
