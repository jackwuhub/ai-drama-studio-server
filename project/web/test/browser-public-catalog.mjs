// PLAYWRIGHT_MODULE=/path/to/playwright-core CHROME_BIN=/path/to/chrome node test/browser-public-catalog.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const entry = '/public-catalog-fixture.js'
const fixture = `
import { createApp, h, reactive } from 'vue'
import Antd, { ConfigProvider, theme } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import Catalog from '/src/modules/public-models/index.vue'
const item = { id: 'happywan-seconds', name: 'HappyWan 按秒版', capability: 'video_generation',
  callable: false, parameters: {}, price: { unit: 'second', rule: '' } }
const priced = { ...item, id: 'fixture-video', name: '视频参考价样例', price: { ...item.price, starting_points: '0.03388' } }
const text = { id:'fixture-text', name:'文本能力样例', capability:'text', parameters:{}, price:{ unit:'token', rule:'' },
  api:[{ protocol:'openai_chat', mode:'native', streaming:true, image_input:true }] }
const records = [item, priced, text]
const state = reactive({ publicModels: records, publicModelsLoaded: true,
  publicText: (text, limit) => (text ?? '').slice(0, limit),
  explain: () => '目录错误',
  loadTab: () => { state.publicModels = [priced] },
  api: { publicModel: async id => records.find(model => model.id === id) } })
const dark = location.search === '?dark'
document.documentElement.dataset.theme = dark ? 'dark' : 'light'
createApp({ render: () => h(ConfigProvider, { componentSize: 'small', theme: { algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm } },
  { default: () => h(Catalog, { state }) }) }).use(Antd).mount('#app')`

let server, browser
try {
  server = await createServer({ root, configFile: false, envFile: false, logLevel: 'error',
    plugins: [vue(), { name: 'public-catalog-fixture', configureServer(vite) {
      vite.middlewares.use((req, res, next) => {
        if (req.url?.split('?')[0] !== '/catalog-fixture') return next()
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
        res.end(`<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="${entry}"></script></html>`)
      })
    }, resolveId(id) { if (id === entry) return id }, load(id) { if (id === entry) return fixture } }],
    server: { host: '127.0.0.1', port: 0, hmr: false },
  })
  await server.listen()
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
  for (const width of [1280, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 840 } })
    page.setDefaultTimeout(8000)
    await page.goto(`${origin}/catalog-fixture?${width === 390 ? 'dark' : 'light'}`)
    await page.getByText('文本 1', { exact:true }).click()
    const textCard = page.getByRole('article').filter({ hasText:'文本能力样例' })
    await textCard.getByText('流式输出', { exact:true }).waitFor()
    await textCard.getByText('图片输入', { exact:true }).waitFor()
    await textCard.getByRole('button', { name:/查看.*详情/ }).click()
    const textDetail = page.locator('.ant-drawer-content')
    await textDetail.getByText('图片输入', { exact:true }).waitFor()
    await page.keyboard.press('Escape')
    await textDetail.waitFor({ state:'hidden' })
    await page.getByText('视频 2', { exact: true }).click()
    const card = page.getByRole('article').filter({ hasText: 'happywan-seconds' })
    await card.getByText('暂不可调用').waitFor()
    await card.getByText('暂无平台售价').waitFor()
    const pricedCard = page.getByRole('article').filter({ hasText: '视频参考价样例' })
    await pricedCard.getByText('0.03388 起').waitFor()
    await card.getByRole('button', { name: /查看.*详情/ }).click()
    const detail = page.locator('.ant-drawer-content')
    await detail.getByText('暂不可调用').waitFor()
    await detail.getByText('暂无平台售价').waitFor()
    assert.equal(await detail.getByText(/复制|调用示例/).count(), 0)
    await page.keyboard.press('Escape')
    await detail.waitFor({ state: 'hidden' })
    await page.getByRole('button', { name: '刷新目录' }).click()
    await card.waitFor({ state: 'detached' })
    await page.getByText('视频 1', { exact: true }).waitFor()
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `catalog page overflows at ${width}px`)
    await page.close()
  }
  process.stdout.write('Public catalog browser checks passed at 1280/390px.\n')
} finally {
  await browser?.close()
  await server?.close()
}
