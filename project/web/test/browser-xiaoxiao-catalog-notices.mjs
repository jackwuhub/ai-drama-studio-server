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
let attempts = 0
const state = reactive({
  upstreamConfiguredExits: ['xiaoxiao'], upstreamSnapshot: {id:'snapshot', source_scope:'channel:xiaoxiao'},
  upstreamOfferings: [], upstreamCatalog: {}, upstreamHasPrimary: false, modelCatalogWarnings: [],
  upstreamChanges: { changes: [{id:'change', source_scope:'channel:xiaoxiao', kind:'changed', model_id:'h3-video-flex',
    fields:[{field:'pricing_cny',before:{raw_price:'¥1/秒'},after:{raw_price:'¥2/秒'}},
      {field:'parameters',before:'old',after:'long parameter description '.repeat(20)}]},
    {id:'removed', source_scope:'channel:xiaoxiao', kind:'removed', model_id:'gone-video',
      fields:[{field:'description',before:'previous model',after:null}]}], sync_notices: [] },
  formatTime: () => '2026-12-24 12:00:00', explain: () => '读取失败，请稍后重试。'.repeat(8),
  api: { async upstreamChannels() {return {items:[]}}, async acknowledgeModelChange() {
    if (++attempts === 1) throw Error('fixture')
  } }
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
  for (const width of [1280,390]) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
    for (const appearance of ['light','dark']) {
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/notice-test?theme=${appearance}`)
      await page.getByRole('button',{name:/更新提醒/}).click()
      const dialog = page.getByRole('dialog',{name:'更新提醒'})
      await dialog.getByText('上游目录移除',{exact:true}).waitFor()
      await dialog.getByText('gone-video',{exact:true}).click()
      await dialog.getByText('previous model',{exact:true}).waitFor()
      await dialog.getByText('h3-video-flex',{exact:true}).click()
      await dialog.getByText('上游目录报价',{exact:true}).waitFor()
      await dialog.getByRole('button',{name:'标为已读：h3-video-flex'}).click()
      await dialog.getByText(/读取失败，请稍后重试/).waitFor()
      await dialog.getByRole('button',{name:'标为已读：h3-video-flex'}).click()
      await dialog.getByRole('button',{name:'标为已读：gone-video'}).click()
      await dialog.getByText('暂无上游更新',{exact:true}).waitFor()
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    }
    await page.close()
  }
  console.log('Catalog notice browser regression passed at 1280/390, light/dark.')
} finally { await browser?.close(); await server?.close() }
