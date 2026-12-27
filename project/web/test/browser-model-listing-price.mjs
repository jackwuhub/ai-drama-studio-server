// PLAYWRIGHT_MODULE=/path/to/playwright CHROME_BIN=/path/to/chrome node test/browser-model-listing-price.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const fixture = `
import { createApp, h } from 'vue'
import Antd, { ConfigProvider } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import Page from '/src/modules/model-diagnostics/index.vue'
const base = {credential_scope:'channel:xiaoxiao', display_name:'测试模型', capability:'video_generation', current_configuration_revision:1}
const media = (min,extra) => ({unit:'second', per_second:min, additive_prices:{dimensions:[{field:'resolution',unit:'second',rates:{low:'0',high:extra}}]}})
const offers = [
  {...base, model_id:'range', offering_id:'range', status:'published', markup_percent:'30', reference_price_rule:media('0.05269','0.05181'), pricing_rule:media('0.068497','0.067353')},
  {...base, model_id:'single', offering_id:'single', status:'draft', markup_percent:'10', reference_price_rule:{unit:'request',per_request:'0.494'}, pricing_rule:{unit:'request',per_request:'0.5434'}},
  {...base, model_id:'missing', offering_id:'missing', status:'draft'},
]
document.documentElement.dataset.theme = matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
createApp({render:()=>h(ConfigProvider,{componentSize:'small'},{default:()=>h(Page,{state:{upstreamOfferings:offers,api:{upstreamChannels:async()=>({items:[]})}}})})}).use(Antd).mount('#app')
`

const server = await createServer({ configFile: false, root: fileURLToPath(new URL('..', import.meta.url)), server: { host: '127.0.0.1', port: 0 }, plugins: [vue(), {
  name: 'price-layout-fixture',
  resolveId(id) { if (id === '/price-layout.js') return '\0price-layout' },
  load(id) { if (id === '\0price-layout') return fixture },
  configureServer(dev) {
    dev.middlewares.use((req, res, next) => {
      if (req.url !== '/price-layout') return next()
      res.setHeader('content-type', 'text/html')
      res.end('<meta name="viewport" content="width=device-width, initial-scale=1"><div id="app"></div><script type="module" src="/price-layout.js"></script>')
    })
  },
}] })
await server.listen()
try {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true })
  try {
    for (const width of [1280, 390]) for (const colorScheme of ['light', 'dark']) {
      const page = await browser.newPage({ viewport: { width, height: 800 }, colorScheme })
      const errors = []
      page.on('pageerror', error => errors.push(error.message))
      await page.goto(server.resolvedUrls.local[0] + 'price-layout')
      async function check(id, upstream, platform) {
        const row = page.locator(`tr[data-row-key="${id}"]`)
        await row.waitFor({ timeout: 10000 })
        for (const [selector, expected] of [['.reference-price', upstream], ['.listing-price', platform]]) {
          const lines = await row.locator(`${selector} > span`).evaluateAll(nodes => nodes.map(el => {
            const box = el.getBoundingClientRect()
            const text = document.createRange()
            text.selectNodeContents(el)
            const runs = [...text.getClientRects()]
            // Multiple font runs can share one line even with distinct rectangles.
            const singleLine = Math.max(...runs.map(run => run.top)) < Math.min(...runs.map(run => run.bottom))
            return { text: el.textContent.trim(), top: box.top, bottom: box.bottom, singleLine }
          }))
          assert.deepEqual(lines.map(line => line.text), expected)
          assert.ok(lines.every((line, i) => !i || line.top >= lines[i - 1].bottom))
          if (expected.length > 1) assert.ok(lines[1].singleLine, `sample amount stays on one line: ${selector} ${JSON.stringify(lines[1])}`)
        }
        const [a, b] = await row.locator('.reference-price, .listing-price').evaluateAll(nodes => nodes.map(el => el.getBoundingClientRect().top))
        assert.equal(a, b, 'both price columns align at the top')
      }
      await check('range', ['元 / 秒', '0.05269–0.1045', '加价 30%'], ['积分 / 秒', '0.068497–0.13585'])
      await page.getByRole('tab', { name: /未上架/ }).click()
      await check('single', ['元 / 次', '0.494', '加价 10%'], ['积分 / 次', '0.5434'])
      await check('missing', ['未记录参考价'], ['暂无平台售价'])
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'the page does not scroll horizontally')
      assert.deepEqual(errors, [])
      await page.close()
      console.log(`${width}px ${colorScheme}: model listing price layout passed`)
    }
  } finally { await browser.close() }
} finally { await server.close() }
