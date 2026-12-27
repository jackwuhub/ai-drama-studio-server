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
import Picker from '/src/modules/model-diagnostics/AddChannelModelModal.vue'
document.documentElement.dataset.theme = matchMedia('(prefers-color-scheme:dark)').matches ? 'dark' : 'light'
const channel = { id:'xiaoxiao', name:'笑笑', adapter:'xiaoxiao', credential_scope:'channel:xiaoxiao' }
const state = { upstreamOfferings:[], explain:String, api:{
  upstreamChannels:async()=>({items:[channel]}), upstreamModels:async()=>({items:[]}),
  upstreamModelIDs:async()=>({model_ids:['test-model']})
} }
createApp({ render:()=>h(ConfigProvider, {componentSize:'small'}, {
  default:()=>h(Picker, {state, onConfigure:()=>window.configured=true})
}) }).use(Antd).mount('#app')
`
const server = await createServer({
  configFile:false, root:fileURLToPath(new URL('..', import.meta.url)), server:{host:'127.0.0.1',port:0},
  plugins:[vue(), { name:'picker-fixture',
    resolveId(id) { if (id === '/picker-fixture.js') return '\0picker-fixture' },
    load(id) { if (id === '\0picker-fixture') return fixture },
    configureServer(s) { s.middlewares.use((req,res,next)=>{
      if (req.url === '/picker-check') {
        res.setHeader('Content-Type','text/html')
        res.end('<div id="app"></div><script type="module" src="/picker-fixture.js"></script>')
      } else next()
    }) },
  }],
})
await server.listen()
const browser = await chromium.launch({ executablePath:process.env.CHROME_BIN, headless:true })
try {
  for (const width of [1280,390]) for (const colorScheme of ['light','dark']) {
    const page = await browser.newPage({ viewport:{width,height:850}, colorScheme })
    await page.goto('http://127.0.0.1:' + server.httpServer.address().port + '/picker-check')
    await page.getByText('test-model',{exact:true}).click()
    assert.equal(await page.getByText('查看渠道参考').count(),0)
    await page.getByLabel('请求接口').click()
    await page.getByText('Chat Completions · /v1/chat/completions',{exact:true}).click()
    await page.getByRole('button',{name:'继续配置'}).click()
    assert.equal(await page.evaluate(()=>window.configured),true)
    await page.close()
  }
  console.log('Picker browser checks passed')
} finally { await browser.close(); await server.close() }
