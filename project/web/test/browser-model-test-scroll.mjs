// PLAYWRIGHT_MODULE=/absolute/path/to/playwright-core CHROME_BIN=/path/to/chrome node test/browser-model-test-scroll.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
  import { createApp, h } from 'vue'
  import Antd, { ConfigProvider, Modal, theme } from 'ant-design-vue'
  import 'ant-design-vue/dist/reset.css'
  import '/src/styles/app.css'
  import '/src/styles/liquid-glass.css'
  import '/src/styles/modal-viewport.css'
  import Test from '/src/modules/model-diagnostics/OperatorModelTestDialog.vue'
  const dark = new URL(location.href).searchParams.get('theme') === 'dark'
  document.documentElement.setAttribute('data-workspace-glass', '')
  document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
  const template = { schema_version: 1, model_id: 'happywan-seconds', capabilities: [{
    id: 'image_generation', label: '文生图', adapter: 'xiaoxiao_image',
    parameters: [{ name: 'prompt', label: '提示词', type: 'text', required: true },
      ...Array.from({ length: 12 }, (_, i) => ({ name: 'field_' + i, label: '参数 ' + i, type: 'text' }))],
    inputs: [], rules: []
  }] }
  const state = { profile: { id: 'fixture' }, explain: () => '读取失败，请稍后重新读取生成结果。'.repeat(8), api: {
    startOperatorModelTest: async request => ({ id: 'fixture-result', model_id: template.model_id,
      mode: request.mode, status: 'succeeded', unsaved_configuration: true, media_ready: true, billing: { status: 'matched' } }),
    operatorModelTestURL: async () => {
      if (new URL(location.href).searchParams.has('mediaError')) throw new Error('fixture')
      return { url: 'data:image/svg+xml,' + encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" width="1200" height="1200"><rect width="100%" height="100%" fill="green"/></svg>') }
    }
  }}
  createApp({ render: () => h(ConfigProvider, {
    theme: { algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm }
  }, () => h(Test, { state, modelId: template.model_id, blocker: '', editingTemplate: template, xiaoxiao: true }))
  }).use(Antd).mount('#app')`
const html = '<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/model-scroll-fixture.js"></script></html>'
let server, browser
try {
  server = await createServer({ root, configFile: false, envFile: false, logLevel: 'error',
    plugins: [vue(), { name: 'model-scroll-fixture', configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url?.split('?')[0] !== '/model-scroll-test') return next()
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
        res.end(html)
      })
    }, resolveId(id) { if (id === '/model-scroll-fixture.js') return id }, load(id) { if (id === '/model-scroll-fixture.js') return fixture } }],
    server: { host: '127.0.0.1', port: 0, hmr: false },
  })
  await server.listen()
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
  const origin = 'http://127.0.0.1:' + server.httpServer.address().port
  for (const width of [1280, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 700 }, reducedMotion: 'reduce' })
    for (const theme of ['light', 'dark']) {
      await page.goto(origin + '/model-scroll-test?theme=' + theme)
      const form = page.locator('.ant-modal-body')
      const footer = page.getByRole('button', { name: '开始测试' })
      await footer.waitFor()
      const dimensions = await form.evaluate(el => {
        const body = el.closest('.ant-modal-body')
        return { scrollable: el.scrollHeight > el.clientHeight, bodyOverflow: getComputedStyle(body).overflowY,
          horizontal: el.scrollWidth > el.clientWidth }
      })
      assert.equal(dimensions.scrollable, true)
      assert.equal(dimensions.bodyOverflow, 'auto')
      assert.equal(dimensions.horizontal, false)
      const before = await footer.boundingBox()
      await form.evaluate(el => { el.scrollTop = el.scrollHeight })
      const after = await footer.boundingBox()
      assert.equal(before.y, after.y)
      assert.ok(after.y + after.height <= 700)
      await footer.click()
      await page.getByText('请填写提示词。').waitFor()
      await page.locator('.test-input-panel textarea').first().fill('fixture')
      await footer.click()
      await page.getByRole('img', { name: '测试模型生成的图片' }).waitFor()
      const retest = page.getByRole('button', { name: '再次测试' })
      await retest.waitFor()
      const visible = await retest.evaluate(el => {
        const rect = el.getBoundingClientRect()
        const hit = document.elementFromPoint(rect.x + rect.width / 2, rect.bottom - 2)
        return rect.top >= 0 && rect.bottom <= innerHeight && (hit === el || el.contains(hit))
      })
      assert.equal(visible, true, 'retest button must be fully visible and clickable')
      await retest.click()
      await footer.waitFor()
      await page.goto(origin + '/model-scroll-test?theme=' + theme + '&mediaError=1')
      await page.locator('.test-input-panel textarea').first().fill('fixture')
      await footer.click()
      await page.getByRole('button', { name: '重新读取结果' }).waitFor()
      await retest.waitFor()
      assert.equal(await retest.isEnabled(), true)
      await retest.click()
      await footer.waitFor()
    }
    await page.close()
  }
  process.stdout.write('Model test scrolling passed at 1280/390 CSS px in both themes.\n')
} finally {
  await browser?.close()
  await server?.close()
}
