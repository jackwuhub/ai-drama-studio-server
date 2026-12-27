import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const video = readFileSync(new URL('../../internal/modeltestfixture/video.mp4', import.meta.url))
const fixture = `
import { createApp, h, reactive } from 'vue'
import Antd, { ConfigProvider, theme } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import Page from '/src/modules/user-generations/index.vue'
const dark = new URL(location.href).searchParams.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass','')
document.documentElement.setAttribute('data-theme',dark ? 'dark' : 'light')
const task = type => ({id:type, type, model:'Fixture', status:'completed', delivery_status:'delivered', download_available:true, result_state:'available',
  ...(type === 'image' ? {result:{outputs:[{type:'image',url:location.origin + '/fixture-image.svg'}]}} : {})})
let failed = false
const state = reactive({generations:[],selectedGeneration:task('image'),busy:false,
  publicText: x => x || '', formatTime: () => '', formatPoints: () => '0',
  api:{async generationURL(id) {
    if(id === 'image') throw Error('unexpected lookup for a provided result')
    if(id === 'video' && !failed) { failed = true; throw Error('fixture') }
    return {url:location.origin + (id === 'image' ? '/fixture-image.svg' : '/fixture-video.mp4')}
  }}
})
window.selectFixture = type => { state.selectedGeneration = task(type) }
createApp({render:()=>h(ConfigProvider,{componentSize:'small',theme:{algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm}},()=>h(Page,{state}))}).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({root,configFile:false,envFile:false,logLevel:'error',plugins:[vue(),{
    name:'generation-url-fixture',configureServer(server) {
      server.middlewares.use((req,res,next) => {
        const path = req.url?.split('?')[0]
        if (path === '/fixture-test') {
          res.setHeader('Content-Type','text/html; charset=utf-8')
          res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><div id="app"></div><script type="module" src="/fixture-generation.js"></script></html>')
        } else if (path === '/fixture-image.svg') {
          res.setHeader('Content-Type','image/svg+xml'); res.end('<svg xmlns="http://www.w3.org/2000/svg" width="100" height="60"><rect width="100" height="60" fill="blue"/></svg>')
        } else if (path === '/fixture-video.mp4') {
          res.setHeader('Content-Type','video/mp4'); res.end(video)
        } else next()
      })
    },resolveId(id) { if(id === '/fixture-generation.js') return id },load(id) { if(id === '/fixture-generation.js') return fixture }
  }],server:{host:'127.0.0.1',port:0,hmr:false}})
  await server.listen()
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  for (const width of [1280,390]) for (const theme of ['light','dark']) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/fixture-test?theme=${theme}`)
    await page.waitForFunction(() => document.querySelector('.preview-frame img')?.naturalWidth > 0)
    await page.evaluate(() => window.selectFixture('video'))
    await page.getByText('加载视频预览',{exact:true}).click()
    await page.getByText('暂时无法加载预览，你可以重试或下载结果。').waitFor()
    await page.getByText('重试预览',{exact:true}).click()
    await page.waitForFunction(() => document.querySelector('.preview-frame video')?.readyState >= 1)
    await page.waitForFunction(() => document.documentElement.scrollWidth <= innerWidth)
    await page.close()
  }
  console.log('Result URLs verified at 1280/390, light/dark.')
} finally { await browser?.close(); await server?.close() }
