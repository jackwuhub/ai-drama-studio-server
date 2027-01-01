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
  async adminOverviewLive() { return { queue: { flow_running: 2 },
    host: { cpu_percent: 23.57, memory_percent: 78.34, disk_percent: 54.51,
      memory_used_bytes: 13453922500, memory_total_bytes: 17179869184,
      disk_used_bytes: 133573000000, disk_total_bytes: 245000000000,
      sampled_at: '2026-12-29T11:41:20+08:00' }, runtime: { worker: {
    state: 'busy', active: 3, workers: [
      { kind: 'processing', active: 2, capacity: 100 },
      { kind: 'billing', active: 1, capacity: 100 },
      { kind: 'processing_failed', active: 0, capacity: 20 },
      { kind: 'billing_failed', active: 0, capacity: 20 }
    ]
  } } } },
  async adminOverviewAiPressure() {
    const sample = { scope: 'local_process', sampled_at: new Date().toISOString(), active: { total: 1 }, requests: 20, p95_ms: 1000, failure_rate: 0.1, completed: 20, failed: 2, timed_out: 1, trend: [] }
    return { ...sample, downstream: sample, upstream: sample }
  },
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
  for (const width of [1280, 900, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 900 }, reducedMotion: 'reduce' })
    for (const theme of ['light', 'dark']) {
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/height-test?theme=${theme}`)
      await page.getByText('下游失败率', { exact: true }).waitFor()
      assert.equal(await page.getByText('10%', { exact: true }).count(), 2)
      await page.getByText('10%', { exact: true }).first().focus()
      await page.getByText('失败 2 / 20，其中超时 1', { exact: true }).first().waitFor()
      const workers = page.locator('.queue-workers > div')
      await workers.first().waitFor()
      if (width === 900) {
        const bounds = await page.locator('.host-card, .live-flow').evaluateAll(els => els.map(el => {
          const { top, bottom } = el.getBoundingClientRect()
          return { top, bottom }
        }))
        assert.equal(bounds.length, 2)
        assert.ok(Math.abs(bounds[0].top - bounds[1].top) <= 1, 'resource and flow cards share a row')
        assert.ok(Math.abs(bounds[0].bottom - bounds[1].bottom) <= 1, 'resource and flow card bottoms align')
        assert.equal(await page.locator('.host-sample .sample-time').count(), 1)
        const diagram = await page.locator('.host-card').evaluate(el => {
          el.style.minHeight = `${el.getBoundingClientRect().height + 120}px`
          const rail = document.querySelector('.live-flow .flow-rail').getBoundingClientRect()
          const svg = document.querySelector('.live-flow svg.flow-compact').getBoundingClientRect()
          return { above: svg.top - rail.top, below: rail.bottom - svg.bottom, height: svg.height }
        })
        assert.ok(diagram.height > 0 && diagram.above > 20, 'diagram uses the additional card height')
        assert.ok(Math.abs(diagram.above - diagram.below) <= 2, 'diagram is vertically centered')
        await page.locator('.host-card').evaluate(el => { el.style.minHeight = '' })
      }
      assert.equal(await workers.count(), 4)
      const tiles = await workers.evaluateAll(els => els.map(el => {
        const box = el.getBoundingClientRect()
        const label = el.querySelector('dt').getBoundingClientRect()
        const count = el.querySelector('dd').getBoundingClientRect()
        return { x: box.x, y: box.y, height: box.height, labelY: label.y, countY: count.y }
      }))
      assert.ok(tiles.every(tile => tile.height <= 48), 'worker tiles remain compact')
      assert.ok(tiles.every(tile => Math.abs(tile.labelY - tile.countY) <= 3), 'labels and counts share a row')
      assert.equal(tiles[0].y, tiles[1].y, 'workers use two columns')
      assert.equal(tiles[0].x, tiles[2].x)
      assert.equal(await page.getByText('计费处理', { exact: true }).count(), 1)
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
  console.log('Overview height verified at 1280, 900 and 390 in light and dark themes.')
} finally {
  await browser?.close()
  await server?.close()
}
