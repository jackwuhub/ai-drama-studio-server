// Run with PLAYWRIGHT_MODULE and CHROME_BIN pointing to local installations.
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
import '/src/styles/modal-viewport.css'
import ClientReleases from '/src/modules/client-releases/index.vue'
const dark = new URL(location.href).searchParams.has('dark')
document.documentElement.setAttribute('data-workspace-glass', '')
document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
window.uploads = []
const state = { formatTime: () => '2027/01/02', api: { request: async (path, method, body) => {
  if (method === 'POST') { window.uploads.push(body.get('version')); throw new Error('上传失败，请重试。'.repeat(40)) }
  return { items: [{ id: 'a', architecture: 'amd64', version: '0.1.010', filename: 'client.exe', size_bytes: 1024, notes: '更新说明'.repeat(80) }], next_versions: { amd64: '0.1.011', arm64: '0.1.001' } }
} } }
createApp({ render: () => h(ConfigProvider, { theme: { algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm } }, () => h(ClientReleases, { state })) }).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({ root, configFile: false, envFile: false, logLevel: 'error',
    plugins: [vue(), { name: 'release-dialog-fixture', configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url?.split('?')[0] !== '/release-dialog-test') return next()
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
        res.end('<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/release-dialog-fixture.js"></script></html>')
      })
    }, resolveId(id) { if (id === '/release-dialog-fixture.js') return id },
      load(id) { if (id === '/release-dialog-fixture.js') return fixture } }],
    server: { host: '127.0.0.1', port: 0, hmr: false },
  })
  await server.listen()
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
  const origin = 'http://127.0.0.1:' + server.httpServer.address().port
  for (const width of [1280, 390]) for (const dark of [false, true]) {
    const page = await browser.newPage({ viewport: { width, height: 700 }, reducedMotion: 'reduce' })
    await page.goto(origin + '/release-dialog-test' + (dark ? '?dark' : ''))
    await page.getByRole('button', { name: '替换安装包' }).click()
    const submit = page.getByRole('button', { name: '确认替换' })
    await submit.waitFor()
    const body = page.locator('.ant-modal-body')
    await page.locator('input[type=file]').setInputFiles({ name: 'client.exe', mimeType: 'application/octet-stream', buffer: Buffer.from('fixture') })
    await page.waitForTimeout(350)
    const initial = await submit.boundingBox()
    await body.evaluate(el => { el.scrollTop = el.scrollHeight })
    const scrolled = await submit.boundingBox()
    assert.ok(Math.abs(initial.y - scrolled.y) < 1, 'footer stays fixed when body scrolls')
    assert.ok(scrolled.y + scrolled.height <= 700)
    await submit.click()
    await page.getByText(/上传失败，请重试/).waitFor()
    assert.deepEqual(await page.evaluate(() => window.uploads), ['0.1.011'])
    assert.equal(await submit.isEnabled(), true)
    await page.getByRole('button', { name: /取\s*消/ }).click()
    await page.close()
  }
  console.log('Release dialog footer, submission and errors passed at 1280/390 in both themes.')
} finally {
  await browser?.close()
  await server?.close()
}
