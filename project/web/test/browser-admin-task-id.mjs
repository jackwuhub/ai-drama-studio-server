import { assertReadableSelectPopup } from './select-popup-assertions.mjs'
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
import Page from '/src/modules/admin-generations/index.vue'
const dark = new URL(location.href).searchParams.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass', '')
document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
const id = '00000000-0000-4000-8000-000000000123'
const task = { id, username: 'operator', type: 'text', status: 'succeeded', model: 'example', delivery_status: 'delivered', settlement_status: 'settled' }
const state = reactive({ adminGenerationFilters: {}, adminGenerations: [], formatTime: () => '2026-12-29 10:00:00',
  formatPoints: () => '—', busy: false, async applyAdminGenerationFilters() {
    state.adminGenerations = state.adminGenerationFilters.task_id === id ? [task] : []
  } })
createApp({ render: () => h(ConfigProvider, { componentSize: 'small', theme: { algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm } }, () => h(Page, { state })) }).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({ root, configFile: false, envFile: false, logLevel: 'error',
    plugins: [vue(), { name: 'task-id-fixture', configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url?.split('?')[0] !== '/task-id-test') return next()
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
        res.end('<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/task-id-fixture.js"></script></html>')
      })
    }, resolveId(id) { if (id === '/task-id-fixture.js') return id }, load(id) { if (id === '/task-id-fixture.js') return fixture } }],
    server: { host: '127.0.0.1', port: 0, hmr: false } })
  await server.listen()
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
  for (const width of [1280, 390]) {
    for (const appearance of ['light', 'dark']) {
      const page = await browser.newPage({ viewport: { width, height: 800 } })
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/task-id-test?theme=${appearance}`)
      await page.locator('.ant-select').nth(1).click()
      await assertReadableSelectPopup(page)
      await page.keyboard.press('Escape')
      const input = page.getByLabel('任务 ID', { exact: true })
      await input.fill('00000000-0000-4000-8000-000000000123')
      await input.press('Enter')
      await page.getByText('operator', { exact: true }).first().waitFor()
      await input.fill('00000000-0000-4000-8000-000000000124')
      await page.getByRole('button', { name: /查\s*询/ }).click()
      await page.getByText('暂无匹配任务').waitFor()
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth))
      await page.close()
    }
  }
} finally {
  await browser?.close()
  await server?.close()
}
