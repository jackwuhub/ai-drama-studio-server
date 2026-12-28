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
import Page from '/src/modules/client-releases/index.vue'
const dark = new URL(location.href).searchParams.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass', '')
document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
const items = [{ id:'one', version:'1.2.3', architecture:'amd64', filename:'old.zip', size_bytes:100, notes:'旧版本', published_at:'2026-12-29T00:00:00Z' }]
let fail = true
const state = { formatTime: () => '2026-12-29', api: { async request(path, method, form) {
  if (!method) return { items: [...items], next_versions: { amd64: items[0]?.version === '1.2.3' ? '1.2.4' : '1.2.5', arm64: '0.1.0' } }
  if (method === 'POST') {
    if (fail) { fail = false; throw new Error('上传失败，请重试') }
    items[0] = { ...items[0], version: form.get('version'), filename: form.get('file').name }
  }
} } }
createApp({ render: () => h(ConfigProvider, { componentSize:'small', theme: { algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm } }, () => h(Page, { state })) }).use(Antd).mount('#app')
`
const html = '<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/release-fixture.js"></script></html>'
let server, browser
try {
  server = await createServer({ root, configFile: false, envFile: false, logLevel: 'error', plugins: [vue(), {
    name: 'release-fixture', configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url?.split('?')[0] !== '/release-test') return next()
        res.setHeader('Content-Type', 'text/html; charset=utf-8'); res.end(html)
      })
    }, resolveId(id) { if (id === '/release-fixture.js') return id }, load(id) { if (id === '/release-fixture.js') return fixture },
  }], server: { host: '127.0.0.1', port: 0, hmr: false } })
  await server.listen()
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
  const origin = 'http://127.0.0.1:' + server.httpServer.address().port
  for (const width of [1280, 390]) for (const appearance of ['light', 'dark']) {
    const page = await browser.newPage({ viewport: { width, height: 800 }, reducedMotion: 'reduce' })
    await page.goto(origin + '/release-test?theme=' + appearance)
    await page.getByText('old.zip', { exact: true }).waitFor()
    await page.getByText('暂无已发布安装包', { exact: true }).waitFor()
    await page.getByRole('button', { name: '替换安装包' }).click()
    const dialog = page.getByRole('dialog')
    await dialog.getByText('上传成功后将覆盖该架构的当前包，旧版本将无法下载。').waitFor()
    assert.equal(await dialog.getByPlaceholder('例如 1.2.3').inputValue(), '1.2.4')
    await dialog.locator('input[type=file]').setInputFiles({ name: 'new.zip', mimeType: 'application/zip', buffer: Buffer.from('PK') })
    await dialog.getByRole('button', { name: '确认替换' }).click()
    await dialog.getByText('上传失败，请重试').waitFor()
    await dialog.getByRole('button', { name: '确认替换' }).click()
    await dialog.waitFor({ state: 'hidden' })
    await page.getByText('new.zip', { exact: true }).waitFor()
    await page.getByText('1.2.4', { exact: true }).waitFor()
    await page.close()
  }
  console.log('Client release cards and upload passed at 1280/390, light/dark')
} finally {
  await browser?.close()
  await server?.close()
}
