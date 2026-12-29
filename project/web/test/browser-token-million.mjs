import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h, ref } from 'vue'
import Antd from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import Editor from '/src/modules/model-diagnostics/PlatformPriceEditor.vue'
const rule = ref({unit:'token', per_1000000_uncached_input:'0.16', per_1000000_output:'0.8',
  per_1000000_cache_read:'0.008', per_1000000_cache_write:'0.2'})
createApp({setup(){ return () => h('div', [
  h(Editor, {modelType:'text', rule:rule.value, capabilities:[], disabled:false, markupPercent:'30', showErrors:true,
    'onUpdate:rule': value => { rule.value = value }}),
  h('pre', {id:'rule'}, JSON.stringify(rule.value)),
  h('button', {onClick:() => { rule.value = {unit:'token', per_1000_uncached_input:'0.16',
    per_1000_output:'0.8', per_1000_cache_read:'0.008', per_1000_cache_write:'0.2'} }}, 'Legacy')
]) }}).use(Antd).mount('#app')
`
const server = await createServer({ root, configFile: false, plugins: [vue(), {
  name:'token-unit-fixture',
  resolveId(id) { if (id === 'virtual:token-unit-test') return '\\0token-unit-test' },
  load(id) { if (id === '\\0token-unit-test') return fixture },
  configureServer(s) { s.middlewares.use(async (req,res,next) => {
    if (req.url !== '/token-unit-test') return next()
    res.setHeader('Content-Type','text/html')
    res.end(await s.transformIndexHtml(req.url, '<div id="app"></div><script type="module" src="/@id/virtual:token-unit-test"></script>'))
  }) }
}], server:{port:0,host:'127.0.0.1'} })
await server.listen()
const browser = await chromium.launch({ executablePath:process.env.CHROME_BIN, headless:true })
try {
  const page = await browser.newPage({ viewport:{width:1280,height:800} })
  await page.goto('http://127.0.0.1:' + server.httpServer.address().port + '/token-unit-test')
  await page.getByText('上游参考价（元 / 百万 Token）').waitFor()
  assert.equal(await page.getByText(/千 Token/).count(), 0)
  const input = page.getByRole('textbox', {name:/每百万未缓存输入 Token/})
  assert.equal(await input.inputValue(), '0.16')
  await page.getByText('0.208', {exact:true}).waitFor()
  await input.fill('0.17')
  const saved = JSON.parse(await page.locator('#rule').textContent())
  assert.equal(saved.per_1000000_uncached_input, '0.17')
  assert.equal(saved.per_1000000_cache_read, '0.008')
  assert.equal(saved.per_1000_uncached_input, undefined)
  const cacheWrite = page.getByRole('textbox', {name:/每百万缓存写入 Token/})
  await cacheWrite.fill('')
  assert.equal(await cacheWrite.getAttribute('aria-invalid'), 'false')
  assert.equal(await cacheWrite.getAttribute('placeholder'), '未配置则跳过')
  assert.equal(JSON.parse(await page.locator('#rule').textContent()).per_1000000_cache_write, undefined)
  await cacheWrite.fill('0')
  assert.equal(JSON.parse(await page.locator('#rule').textContent()).per_1000000_cache_write, '0')
  await cacheWrite.fill('invalid')
  assert.equal(await cacheWrite.getAttribute('aria-invalid'), 'true')
  await page.getByRole('status').getByText(/缓存写入/).waitFor()
  await page.getByRole('button', {name:'Legacy'}).click()
  assert.equal(await input.inputValue(), '160')
  await input.fill('161')
  const converted = JSON.parse(await page.locator('#rule').textContent())
  assert.equal(converted.per_1000000_uncached_input, '161')
  assert.equal(converted.per_1000000_cache_read, '8')
  assert.equal(converted.per_1000_uncached_input, undefined)
  await page.setViewportSize({width:390,height:800})
  await page.getByText('上游参考价（元 / 百万 Token）').waitFor()
  console.log('Million-token editor verified at desktop and narrow widths')
} finally { await browser.close(); await server.close() }
