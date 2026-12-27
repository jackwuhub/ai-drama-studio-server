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
import '/src/styles/liquid-glass.css'
import Parameters from '/src/modules/generations/GenerationParameters.vue'
document.documentElement.dataset.theme = matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
const details = location.search.includes('empty') ? {} : {
  parameters: [{ name:'resolution', label:'分辨率', value:'1080p' }, { name:'duration_seconds', label:'时长', value:'5' }],
  actual_seconds: 5, video_resolution: { width:1920, height:1080 }
}
createApp({ render: () => h(ConfigProvider, { componentSize:'small' }, {
  default: () => h(Parameters, { type:'video', details })
}) }).use(Antd).mount('#app')
`
const server = await createServer({
  configFile:false, root:fileURLToPath(new URL('..', import.meta.url)), server:{ host:'127.0.0.1', port:0 },
  plugins:[vue(), {
    name:'generation-parameters-fixture',
    resolveId(id) { if (id === '/parameters-fixture.js') return '\0parameters-fixture' },
    load(id) { if (id === '\0parameters-fixture') return fixture },
    configureServer(s) { s.middlewares.use((req,res,next) => {
      if (req.url?.startsWith('/parameters-test')) { res.setHeader('Content-Type','text/html'); res.end('<div id="app"></div><script type="module" src="/parameters-fixture.js"></script>') }
      else next()
    }) },
  }],
})
await server.listen()
const browser = await chromium.launch({ executablePath:process.env.CHROME_BIN, headless:true })
try {
  const address = server.httpServer.address()
  for (const width of [1280, 390]) for (const theme of ['light','dark']) {
    const page = await browser.newPage({ viewport:{ width, height:800 }, colorScheme:theme })
    await page.goto(`http://127.0.0.1:${address.port}/parameters-test`)
    await page.getByText('1080p', { exact:true }).waitFor()
    assert.equal(await page.getByText('实际视频时长').count(), 1)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
    await page.goto(`http://127.0.0.1:${address.port}/parameters-test?empty`)
    await page.getByText('暂无已记录的请求参数').waitFor()
    assert.equal(await page.getByText('实际视频时长').count(), 0)
    await page.close()
  }
  console.log('Generation parameter browser checks passed')
} finally { await browser.close(); await server.close() }
