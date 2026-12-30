import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h } from 'vue'
import Antd, { Card, ConfigProvider, theme } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import PackageCards from '/src/modules/payment/PackageCards.vue'
const params = new URL(location.href).searchParams
const dark = params.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass','')
document.documentElement.setAttribute('data-theme',dark ? 'dark' : 'light')
const packages = Array.from({length:6},(_,i)=>({id:String(i),name:i === 0 && params.has('long') ? '很长的套餐名称'.repeat(12) : '积分套餐 '+i,points:(i+1)*100,basePriceFen:10000,priceFen:10100}))
const draft = {name:'预览套餐',points:100,basePriceFen:10000,priceFen:10100}
createApp({render:()=>h(ConfigProvider,{componentSize:'small',theme:{algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm}},()=>h(Card,{title:'购买积分'},()=>h(PackageCards,params.has('preview') ? {preview:true,draft} : {packages}))) }).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({root,configFile:false,envFile:false,logLevel:'error',plugins:[vue(),{
    name:'package-layout-fixture',configureServer(server) {
      server.middlewares.use((req,res,next)=>{
        if(req.url?.split('?')[0] !== '/package-layout-test') return next()
        res.setHeader('Content-Type','text/html; charset=utf-8')
        res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><style>body{margin:0}</style><main style="padding:14px"><div id="app"></div></main><script type="module" src="/package-layout-fixture.js"></script></html>')
      })
    },resolveId(id){if(id === '/package-layout-fixture.js') return id},load(id){if(id === '/package-layout-fixture.js') return fixture}
  }],server:{host:'127.0.0.1',port:0,hmr:false}})
  await server.listen()
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  for(const width of [1800,1280,390]) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
    for(const theme of ['light','dark']) for(const mode of ['', '&long=1', '&preview=1']) {
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/package-layout-test?theme=${theme}${mode}`)
      await page.locator('.package-option').first().waitFor()
      const layout = await page.locator('.package-grid').evaluate(grid=>{
        const bounds = grid.getBoundingClientRect()
        return {left:bounds.left,right:bounds.right,scroll:document.documentElement.scrollWidth,viewport:innerWidth,
          cards:[...grid.children].map(el=>{const r=el.getBoundingClientRect();return {left:r.left,right:r.right,top:r.top,bottom:r.bottom}})}
      })
      assert.ok(layout.scroll <= layout.viewport, `no page overflow at ${width} ${theme} ${mode}: ${JSON.stringify(layout)}`)
      const rows = Map.groupBy(layout.cards, card=>card.top)
      for(const cards of rows.values()) {
        assert.ok(Math.abs(cards[0].left-layout.left)<2, 'row starts at grid edge')
        assert.ok(Math.abs(cards.at(-1).right-layout.right)<2, 'every row fills available width')
        assert.ok(cards.every(c=>Math.abs(c.bottom-cards[0].bottom)<2), 'cards align within each row')
      }
      if(width === 390) assert.equal(rows.size,layout.cards.length,'narrow screen uses one column')
    }
    await page.close()
  }
  console.log('Package layouts verified at 1800/1280/390, light/dark, long names and preview.')
} finally {await browser?.close(); await server?.close()}
