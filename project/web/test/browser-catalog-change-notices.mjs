import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const fixture = `
import { createApp, h, reactive } from 'vue'
import Antd, { ConfigProvider, theme } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import '/src/styles/modal-viewport.css'
import ModelDiagnostics from '/src/modules/model-diagnostics/index.vue'
const dark = matchMedia('(prefers-color-scheme: dark)').matches
document.documentElement.dataset.theme = dark ? 'dark' : 'light'
document.documentElement.setAttribute('data-workspace-glass', '')
const scope = 'channel:xiaoxiao'
const modelId = 'catalog-change-' + 'longmodelid'.repeat(12)
const changes = []
const state = reactive({ upstreamChanges: { changes }, upstreamConfiguredExits: ['xiaoxiao'],
  upstreamOfferings: [], upstreamHasPrimary: false, formatTime: () => '09:58', explain: error => error.message,
  api: { upstreamChannels: async () => ({ items: [] }), upstreamModelIDs: async () => {
    window.idReads = (window.idReads || 0) + 1
    return { model_ids: Array.from({ length: 38 }, (_, i) => 'unconfigured-' + i) }
  }, acknowledgeModelChange: async () => {
    if (!window.allowAck) throw new Error('读取提醒失败：' + '上游错误长说明'.repeat(30) + 'upstreamError'.repeat(20))
  } }
})
window.showChange = () => state.upstreamChanges.changes.push({ id:'notice-1', kind:'changed', source_scope:scope,
  observed_at:'2026-12-27T01:58:00Z', model_id:modelId, fields:[
    { field:'description', before:'旧说明：' + '长内容正常折行'.repeat(20), after:'新说明：\\n' + 'testLongModelParameter'.repeat(16) },
    { field:'pricing_cny', before:{ per_second:0.1 }, after:{ per_second:0.2 } },
  ] })
createApp({ render: () => h(ConfigProvider, { componentSize:'small', theme:{ algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm } }, {
  default: () => h(ModelDiagnostics, { state })
}) }).use(Antd).mount('#app')
`
const server = await createServer({ configFile:false, root:fileURLToPath(new URL('..', import.meta.url)),
  server:{ host:'127.0.0.1', port:0 }, plugins:[vue(), {
    name:'catalog-notice-fixture',
    resolveId(id) { if (id === '/catalog-notice-fixture.js') return '\0catalog-notice-fixture' },
    load(id) { if (id === '\0catalog-notice-fixture') return fixture },
    configureServer(s) { s.middlewares.use((req,res,next) => {
      if (req.url !== '/catalog-notice-check') return next()
      res.setHeader('Content-Type','text/html; charset=utf-8')
      res.end('<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width, initial-scale=1"><div id="app"></div><script type="module" src="/catalog-notice-fixture.js"></script></html>')
    }) },
  }],
})
await server.listen()
let browser
try {
  browser = await chromium.launch({ executablePath:process.env.CHROME_BIN, headless:true })
  for (const width of [1280,390]) for (const colorScheme of ['light','dark']) {
    const page = await browser.newPage({ viewport:{ width, height:850 }, colorScheme, reducedMotion:'reduce' })
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/catalog-notice-check`)
    await page.getByRole('button', { name:'添加模型', exact:true }).waitFor()
    assert.equal(await page.getByRole('button', { name:/更新提醒/ }).count(), 0)
    assert.equal(await page.evaluate(() => window.idReads ?? 0), 0)
    await page.evaluate(() => window.showChange())
    const bell = page.getByRole('button', { name:'更新提醒，1 条未读' })
    await bell.click()
    const dialog = page.getByRole('dialog', { name:'更新提醒' })
    await dialog.locator('summary').press('Enter')
    const comparison = dialog.getByRole('region', { name:'变更前后对照' })
    await comparison.getByText('{"per_second":0.2}', { exact:true }).waitFor()
    const box = await comparison.evaluate(el => {
      const [before, after] = Array.from(el.querySelectorAll('tbody tr:first-child td')).slice(1)
      return { before:before.offsetWidth, after:after.offsetWidth, sameRow:before.offsetTop === after.offsetTop,
        localScroll:el.scrollWidth > el.clientWidth, outerScroll:el.closest('.ant-modal-body').scrollWidth > el.closest('.ant-modal-body').clientWidth }
    })
    assert.ok(box.sameRow && box.before >= 150 && box.after >= 150, JSON.stringify(box))
    assert.equal(box.localScroll, width === 390)
    assert.equal(box.outerScroll, false)
    if (width === 390) {
      await comparison.focus()
      await comparison.press('ArrowRight')
      await page.waitForFunction(() => document.querySelector('.price-comparison').scrollLeft > 0)
    }
    const ack = dialog.getByRole('button', { name:/标为已读：catalog-change/ })
    const summaryBox = await dialog.locator('summary').boundingBox()
    const ackBox = await ack.boundingBox()
    assert.ok(summaryBox && ackBox && ackBox.y >= summaryBox.y && ackBox.y < summaryBox.y + 28,
      '标为已读应与模型摘要位于同一行')
    assert.ok(ackBox.x + ackBox.width <= summaryBox.x + summaryBox.width + 1)
    await ack.click()
    const alert = dialog.getByRole('alert')
    await alert.waitFor()
    const bodyBox = await dialog.locator('.ant-modal-body').evaluate(el => ({ client:el.clientWidth, scroll:el.scrollWidth }))
    assert.equal(bodyBox.client, bodyBox.scroll)
    assert.ok((await ack.boundingBox()).y - ((await alert.boundingBox()).y + (await alert.boundingBox()).height) >= 14)
    await page.evaluate(() => { window.allowAck = true })
    await ack.click()
    await dialog.getByText('暂无上游更新', { exact:true }).waitFor()
    assert.equal(await page.getByRole('button', { name:/更新提醒/ }).count(), 0)
    await page.close()
  }
  console.log('Catalog change notice browser checks passed (1280/390 px, light/dark).')
} finally { await browser?.close(); await server.close() }
