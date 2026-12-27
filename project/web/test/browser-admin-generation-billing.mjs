// PLAYWRIGHT_MODULE=/absolute/path/to/playwright-core CHROME_BIN=/absolute/path/to/chromium node test/browser-admin-generation-billing.mjs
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
  import Page from '/src/modules/admin-generations/index.vue'
  const search = new URL(location.href).searchParams
  const dark = search.get('theme') === 'dark'
  document.documentElement.setAttribute('data-workspace-glass', '')
  document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
  const task = { id: '00000000-0000-0000-0000-000000000001', username: 'test-operator-fixture', type: 'text', status: 'succeeded',
    model: 'gpt-6.2-sol', delivery_status: 'delivered', settlement_status: 'awaiting_evidence', refunded_points: '0' }
  let detailCalls = 0
  const state = { adminGenerationFilters: {}, adminGenerations: [task], formatPoints: value => value ?? '—', formatTime: () => '2026-12-24 10:02:18',
    api: { async adminMediaDetail() {
      if (search.get('error') && ++detailCalls === 1) throw new Error('test failure')
      return { id: task.id, type: 'text', settlement_reason: 'missing_request_id', billing_details: {
        current_pricing_mode: 'token', current_billing_basis: 'response_usage',
        pricing_mode: 'tiered', billing_basis: 'original_statement', usage_source: 'response', input_tokens: 13031, output_tokens: 0,
      } }
    } } }
  createApp({ render: () => h(ConfigProvider, { componentSize: 'small', theme: { algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm } }, () => h(Page, { state })) })
    .use(Antd).mount('#app')`
const html = '<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/admin-billing-fixture.js"></script></html>'

let server, browser
try {
  server = await createServer({ root, configFile: false, envFile: false, logLevel: 'error',
    plugins: [vue(), { name: 'admin-billing-fixture', configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url?.split('?')[0] !== '/admin-billing-test') return next()
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
        res.end(html)
      })
    }, resolveId(id) { if (id === '/admin-billing-fixture.js') return id }, load(id) { if (id === '/admin-billing-fixture.js') return fixture } }],
    server: { host: '127.0.0.1', port: 0, hmr: false },
  })
  await server.listen()
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
  for (const width of [1280, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 800 }, reducedMotion: 'reduce' })
    page.setDefaultTimeout(5000)
    for (const appearance of ['light', 'dark']) {
      await page.goto(`${origin}/admin-billing-test?theme=${appearance}&error=1`)
      await page.getByText('待结算', { exact: true }).first().waitFor()
      await page.getByRole('button', { name: '查看任务详情' }).click()
      const drawer = page.locator('.ant-drawer-content').filter({ hasText: '任务详情' })
      const billing = drawer.getByRole('region', { name: '计费明细' })
      const retry = billing.getByRole('button', { name: '重试', exact: true })
      await retry.waitFor()
      const error = billing.getByText('暂时无法读取最新计费明细。', { exact: true })
      const [errorBox, retryBox] = await Promise.all([error.boundingBox(), retry.boundingBox()])
      assert.ok(retryBox.y - errorBox.y - errorBox.height >= 14)
      await retry.click()
      await billing.getByText('13,031', { exact: true }).waitFor()
      await billing.getByText('0', { exact: true }).waitFor()
      await billing.getByText('未记录', { exact: true }).waitFor()
      await billing.getByText('生成回传', { exact: true }).waitFor()
      await billing.getByText('核实结算', { exact: true }).waitFor()
      await billing.getByText('当前模型计费方式', { exact: true }).waitFor()
      await billing.getByText('按 Token 计费', { exact: true }).waitFor()
      await billing.getByText('任务计费方式', { exact: true }).waitFor()
      await billing.getByText('分阶梯计费', { exact: true }).waitFor()
      await drawer.getByText('缺少上游请求 ID，无法自动匹配账单', { exact: true }).waitFor()
      assert.ok(await billing.evaluate(el => el.scrollWidth <= el.clientWidth))
      const close = drawer.locator('.ant-drawer-close')
      await close.focus()
      await page.keyboard.press('Enter')
      await billing.waitFor({ state: 'hidden' })
    }
    await page.close()
  }
  process.stdout.write('Admin billing drawer passed at 1280/390 CSS px in both themes.\n')
} finally {
  await browser?.close()
  await server?.close()
}
