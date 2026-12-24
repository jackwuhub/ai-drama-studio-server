import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h } from 'vue'
import Antd, { ConfigProvider, theme } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import Page from '/src/modules/admin-overview/index.vue'
const dark = new URL(location.href).searchParams.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass', '')
document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
const trend = Array.from({ length: 30 }, (_, i) => ({
  date: '2026-12-' + String(i + 1).padStart(2, '0'), calls: i + 1, calls_by_type: { text: i + 1 }
}))
const models = Array.from({ length: 6 }, (_, i) => ({
  model_id: 'model-' + i, model_name: 'model-' + i, capability: 'text', calls: i + 1
}))
const state = { api: {
  async adminOverviewLive() { return {} },
  async adminOverviewAiPressure() { return {} },
  async adminOverviewHistory() { return { stats: { generated_at: '2027-01-01T00:00:00Z', trend, models } } }
} }
createApp({ render: () => h(ConfigProvider, { theme: { algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm } }, () => h(Page, { state })) }).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({ root, configFile: false, envFile: false, logLevel: 'error',
    plugins: [vue(), { name: 'overview-height-fixture', configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url?.split('?')[0] !== '/height-test') return next()
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
        res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/height-fixture.js"></script></html>')
      })
    }, resolveId(id) { if (id === '/height-fixture.js') return id }, load(id) { if (id === '/height-fixture.js') return fixture } }],
    server: { host: '127.0.0.1', port: 0, hmr: false }
  })
  await server.listen()
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
  for (const width of [1280, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 900 }, reducedMotion: 'reduce' })
    for (const theme of ['light', 'dark']) {
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/height-test?theme=${theme}`)
      await page.getByLabel('每日使用趋势展示方式').locator('.ant-segmented-item').filter({ hasText: '列表' }).click()
      await page.getByLabel('模型排行展示方式').locator('.ant-segmented-item').filter({ hasText: '列表' }).click()
      await page.getByRole('region', { name: '模型排行明细' }).waitFor()
      const sizes = await page.locator('.analysis-grid .analysis-viewport').evaluateAll(els => els.map(el => el.getBoundingClientRect().height))
      assert.deepEqual(sizes, [240, 240])
      const scroll = await page.getByRole('region', { name: '每日调用统计明细' }).evaluate(el => ({ height: el.clientHeight, content: el.scrollHeight }))
      assert.ok(scroll.content > scroll.height, 'long trend scrolls inside the viewport')
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'no page horizontal overflow')
    }
    await page.close()
  }
  console.log('Overview height verified at 1280 and 390 in light and dark themes.')
} finally {
  await browser?.close()
  await server?.close()
}
