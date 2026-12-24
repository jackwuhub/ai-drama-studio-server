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
  import Owner from '/src/modules/model-diagnostics/ModelOperationsModal.vue'
  import Test from '/src/modules/model-diagnostics/OperatorModelTestModal.vue'
  const dark = new URL(location.href).searchParams.get('theme') === 'dark'
  document.documentElement.setAttribute('data-workspace-glass', '')
  document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
  const template = { schema_version: 1, model_id: 'happywan-seconds', capabilities: [{
    id: 'video_generation', label: '视频生成', adapter: 'aicost_video',
    parameters: [{ name: 'prompt', label: '提示词', type: 'text', required: true },
      ...Array.from({ length: 12 }, (_, i) => ({ name: 'field_' + i, label: '参数 ' + i, type: 'text' }))],
    inputs: [], rules: []
  }] }
  createApp({ components: { Owner }, render: () => h(ConfigProvider, {
    theme: { algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm }
  }, () => h(Modal, { open: true, centered: true, title: '连通性测试', wrapClassName: 'model-test-wrap',
    width: 'min(980px, calc(100vw - 24px))', footer: null }, () => h(Test, {
      state: { profile: { id: 'fixture' } }, modelId: template.model_id, blocker: '', editingTemplate: template, currentOnly: true, xiaoxiao: true
    }))) }).use(Antd).mount('#app')`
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
      const form = page.locator('.operator-test')
      const footer = page.getByRole('button', { name: '开始测试' })
      await footer.waitFor()
      const dimensions = await form.evaluate(el => {
        const body = el.closest('.ant-modal-body')
        return { scrollable: el.scrollHeight > el.clientHeight, bodyOverflow: getComputedStyle(body).overflowY,
          horizontal: el.scrollWidth > el.clientWidth }
      })
      assert.equal(dimensions.scrollable, true)
      assert.equal(dimensions.bodyOverflow, 'hidden')
      assert.equal(dimensions.horizontal, false)
      const before = await footer.boundingBox()
      await form.evaluate(el => { el.scrollTop = el.scrollHeight })
      const after = await footer.boundingBox()
      assert.equal(before.y, after.y)
      assert.ok(after.y + after.height <= 700)
    }
    await page.close()
  }
  process.stdout.write('Model test scrolling passed at 1280/390 CSS px in both themes.\n')
} finally {
  await browser?.close()
  await server?.close()
}
