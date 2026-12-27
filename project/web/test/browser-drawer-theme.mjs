// PLAYWRIGHT_MODULE=/path/to/playwright CHROME_BIN=/path/to/chrome node test/browser-drawer-theme.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h, ref } from 'vue'
import Antd, { Drawer } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
const params = new URLSearchParams(location.search)
document.documentElement.dataset.workspaceGlass = ''
document.documentElement.dataset.theme = params.get('theme') || 'light'
const open = ref(true)
createApp({render:()=>h('main', {class:'pro-content'}, [
  h('button', {onClick:()=>open.value=true}, '打开详情'),
  h(Drawer, {open:open.value, title:params.get('workspace') === 'admin' ? '模型能力详情' : '模型详情',
    width:'min(620px, 100vw)', onClose:()=>open.value=false},
    {default:()=>h('p', '文本生成 · 图片输入 · 平台价格参数')})
])}).use(Antd).mount('#app')
`
const server = await createServer({configFile:false, root, server:{host:'127.0.0.1',port:0}, plugins:[vue(), {
  name:'drawer-theme-fixture',
  resolveId(id) { if (id === '/drawer-theme-fixture.js') return '\0drawer-theme-fixture' },
  load(id) { if (id === '\0drawer-theme-fixture') return fixture },
  configureServer(server) {
    server.middlewares.use((req,res,next) => {
      if (req.url?.split('?')[0] !== '/drawer-theme-test') return next()
      res.setHeader('Content-Type','text/html')
      res.end('<div id="app"></div><script type="module" src="/drawer-theme-fixture.js"></script>')
    })
  },
}]})
await server.listen()
let browser
try {
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN, headless:true})
  const address = server.httpServer.address()
  for (const workspace of ['user','admin']) for (const theme of ['light','dark']) for (const width of [1280,390]) {
    const page = await browser.newPage({viewport:{width,height:800}})
    await page.goto(`http://127.0.0.1:${address.port}/drawer-theme-test?workspace=${workspace}&theme=${theme}`)
    const drawer = page.locator('.ant-drawer-content')
    await drawer.waitFor()
    const style = await drawer.evaluate(el => {
      const css = getComputedStyle(el)
      return {background:css.backgroundColor, blur:css.backdropFilter, width:el.getBoundingClientRect().width}
    })
    assert.match(style.background, theme === 'light' ? /(?:0\.84|84%)/ : /(?:0\.8|80%)/, `${workspace} ${theme}: translucent surface`)
    assert.match(style.blur, /blur\(4\.5px\)/)
    assert.ok(style.width <= width)
    await page.getByRole('button', {name:'Close',exact:true}).click()
    await drawer.waitFor({state:'hidden'})
    await page.close()
  }
  console.log('Drawer theme checks passed for both workspaces at 1280 and 390 px.')
} finally {
  await browser?.close()
  await server.close()
}
