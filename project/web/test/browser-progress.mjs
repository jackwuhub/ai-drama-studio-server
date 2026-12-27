// PLAYWRIGHT_MODULE=/path/to/playwright CHROME_BIN=/path/to/chrome node test/browser-progress.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
  import { createApp, h, reactive } from 'vue'
  import '/src/styles/app.css'
  import '/src/styles/liquid-glass.css'
  import SmoothProgress from '/src/components/SmoothProgress.vue'
  import GenerationProgress from '/src/modules/generations/GenerationProgress.vue'
  const theme = new URL(location.href).searchParams.get('theme') || 'light'
  document.documentElement.setAttribute('data-workspace-glass', '')
  document.documentElement.setAttribute('data-theme', theme)
  const task = (progress, extra = {}) => ({ status: 'running', type: 'video', delivery_status: 'pending', progress, ...extra })
  const polled = reactive(task({ stage: 'caching_result', percent: 60 }, { type: 'image' }))
  window.pushProgress = (progress, extra = {}) => Object.assign(polled, { progress }, extra)
  const tasks = [
    ['generation', task({ stage: 'generating', cache_required: true, percent: 80 })],
    ['caching', task({ stage: 'caching_result', cache_required: true, percent: 60 })],
    ['cache-unknown', task({ stage: 'caching_result', cache_required: true })],
    ['legacy-fetching', task({ stage: 'fetching_result', cache_required: true, percent: 100 })],
    ['awaiting-delivery', task({ stage: 'caching_result', cache_required: true, percent: 100 }, { status: 'succeeded' })],
    ['delivered', task({ stage: 'caching_result', cache_required: true }, { status: 'settlement_pending', delivery_status: 'delivered' })],
    ['without-cache', task({ stage: 'generating', cache_required: false, percent: 80 }, { type: 'text' })],
    ['failed-cache', task({ stage: 'caching_result', cache_required: true, percent: 60 }, { status: 'failed', delivery_status: 'failed' })],
    ['polled', polled],
  ]
  createApp({ render: () => h('main', { class: 'pro-content', style: 'padding: 24px' }, [
    h(SmoothProgress, { percent: 60, label: '生成进度' }),
    h(SmoothProgress, { label: '等待结果' }),
    h(SmoothProgress, { percent: 100, label: '已完成' }),
    ...tasks.map(([id, task]) => h('div', { id }, [h(GenerationProgress, { task })]))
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
      assert.equal(await page.getByRole('progressbar', { name: '已完成' }).first().getAttribute('aria-valuenow'), '100')
      for (const [id, label, percent] of [
        ['generation', '正在生成', '40'], ['caching', '正在缓存结果', '80'],
        ['cache-unknown', '正在缓存结果', null], ['legacy-fetching', '正在缓存结果', null],
        ['awaiting-delivery', '正在缓存结果', '99.99'], ['delivered', '已完成', '100'],
        ['without-cache', '处理中', '80']
      ]) {
        const row = page.locator(`#${id}`)
        assert.equal(await row.getByRole('progressbar', { name: label }).getAttribute('aria-valuenow'), percent)
        assert.deepEqual(await row.locator('.progress-label > span').allTextContents(), percent === null ? [label] : [label, `${percent}%`])
        assert.ok(await row.locator('.generation-progress').evaluate(el => el.scrollWidth <= el.clientWidth), `${id} fits its row`)
      }
      assert.equal(await page.locator('#failed-cache').innerText(), '交付失败')
      assert.equal(await page.locator('#failed-cache').getByRole('progressbar').count(), 0)
      const polled = page.locator('#polled')
      for (const [stage, raw, label, percent, delivery] of [
        ['caching_result', 60, '正在缓存结果', '80'],
        ['caching_retry', 60, '正在重试下载', null],
        ['caching_retry', undefined, '正在重试下载', null],
        ['caching_result', 0, '正在缓存结果', null],
        ['caching_result', undefined, '正在缓存结果', null],
        ['caching_result', 24, '正在缓存结果', '62'],
        ['caching_retry', undefined, '已完成', '100', 'delivered'],
      ]) {
        await page.evaluate(({ stage, raw, delivery }) => {
          window.pushProgress({ stage, percent: raw }, delivery ? { delivery_status: delivery } : {})
        }, { stage, raw, delivery })
        assert.equal(await polled.getByRole('progressbar', { name: label }).getAttribute('aria-valuenow'), percent)
        assert.deepEqual(await polled.locator('.progress-label > span').allTextContents(), percent === null ? [label] : [label, `${percent}%`])
        assert.ok(await polled.locator('.generation-progress').evaluate(el => el.scrollWidth <= el.clientWidth))
      }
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
