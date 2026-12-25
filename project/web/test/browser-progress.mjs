// PLAYWRIGHT_MODULE=/path/to/playwright CHROME_BIN=/path/to/chrome node test/browser-progress.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
  import { createApp, h } from 'vue'
  import '/src/styles/app.css'
  import '/src/styles/liquid-glass.css'
  import SmoothProgress from '/src/components/SmoothProgress.vue'
  const theme = new URL(location.href).searchParams.get('theme') || 'light'
  document.documentElement.setAttribute('data-workspace-glass', '')
  document.documentElement.setAttribute('data-theme', theme)
  createApp({ render: () => h('main', { class: 'pro-content', style: 'padding: 24px' }, [
    h(SmoothProgress, { percent: 60, label: '生成进度' }),
    h(SmoothProgress, { label: '等待结果' }),
    h(SmoothProgress, { percent: 100, label: '已完成' })
  ]) }).mount('#app')
`
const html = '<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/progress-fixture.js"></script></html>'
let server, browser
try {
  server = await createServer({ root, configFile: false, envFile: false, logLevel: 'error',
    plugins: [vue(), { name: 'progress-fixture', configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url?.split('?')[0] !== '/progress-test') return next()
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
        res.end(html)
      })
    }, resolveId(id) { if (id === '/progress-fixture.js') return id },
    load(id) { if (id === '/progress-fixture.js') return fixture } }],
    server: { host: '127.0.0.1', port: 0, hmr: false }
  })
  await server.listen()
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
  const origin = 'http://127.0.0.1:' + server.httpServer.address().port
  for (const width of [1280, 390]) {
    for (const theme of ['light', 'dark']) {
      const page = await browser.newPage({ viewport: { width, height: 400 }, reducedMotion: 'reduce' })
      await page.goto(origin + '/progress-test?theme=' + theme)
      const known = page.getByRole('progressbar', { name: '生成进度' })
      const unknown = page.getByRole('progressbar', { name: '等待结果' })
      await known.waitFor()
      assert.equal(await known.getAttribute('aria-valuenow'), '60')
      assert.equal(await unknown.getAttribute('aria-valuenow'), null)
      assert.equal(await page.getByRole('progressbar', { name: '已完成' }).getAttribute('aria-valuenow'), '100')
      const style = await known.evaluate(el => {
        const css = getComputedStyle(el)
        return { shadow: css.boxShadow, image: css.backgroundImage, width: el.getBoundingClientRect().width }
      })
      assert.ok(style.width > 0 && style.shadow !== 'none' && style.image.includes('gradient'))
      assert.equal(await unknown.locator('.progress-fill').evaluate(el => getComputedStyle(el).animationName), 'none')
      await page.emulateMedia({ reducedMotion: 'no-preference' })
      assert.match(await unknown.locator('.progress-fill').evaluate(el => getComputedStyle(el).animationName), /^progress-travel-/)
      const session = await page.context().newCDPSession(page)
      await session.send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-reduced-transparency', value: 'reduce' }] })
      assert.equal(await known.evaluate(el => getComputedStyle(el).backgroundImage), 'none')
      await session.send('Emulation.setEmulatedMedia', { features: [] })
      await page.emulateMedia({ forcedColors: 'active' })
      assert.equal(await known.evaluate(el => getComputedStyle(el).backgroundImage), 'none')
      await page.close()
    }
  }
} finally {
  await browser?.close()
  await server?.close()
}
