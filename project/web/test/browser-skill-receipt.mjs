import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h, reactive } from 'vue'
import Antd, { ConfigProvider, theme } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import Page from '/src/modules/skills/SkillCatalogView.vue'
const dark = new URL(location.href).searchParams.get('theme') === 'dark'
document.documentElement.setAttribute('data-workspace-glass', '')
document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
const stages = [{id:'entities',label:'实体',available:true}]
const groups = [
  {id:'art',label:'画风',items:[{id:'art.photoreal-filmic',label:'电影写实',stages},{id:'art.guofeng-3d',label:'国风 3D',stages}]},
  {id:'story',label:'题材',items:[{id:'story.drama',label:'剧情',stages}]},
  {id:'cinema',label:'摄影',items:[]},{id:'era',label:'时代',items:[]}
]
let calls = 0
const state = reactive({ skillCatalog:{categories:groups}, api:{
  async skillSceneOptions() { return {items:groups.flatMap(g=>g.items.map(i=>({...i,kind:g.id})))} },
  async skillRehearsal(input) {
    if (++calls > 1) throw new Error('装配失败，请重新读取选项。'.repeat(8))
    if (!input.option_ids.includes('art.guofeng-3d')) throw new Error('选错画风')
    const manifest = {image_style:{'art.guofeng-3d':{style_tags_en:'Guofeng 3D feature animation',asset_surface:'stylized Chinese feature CG'}},primary_media:{'art.guofeng-3d':'Guofeng 3D feature animation'}}
    return {manuals:[],assembled_bytes:42,manifest,manifest_headers:{'X-Skill-Manifest':'A'.repeat(400)}}
  }
}})
createApp({render:()=>h(ConfigProvider,{componentSize:'small',theme:{algorithm:dark ? theme.darkAlgorithm : theme.defaultAlgorithm}},()=>h(Page,{state}))}).use(Antd).mount('#app')
`
let server, browser
try {
  server = await createServer({root, configFile:false, envFile:false, logLevel:'error', plugins:[vue(),{
    name:'receipt-fixture', configureServer(server) {
      server.middlewares.use((req,res,next)=>{
        if(req.url?.split('?')[0] !== '/receipt-test') return next()
        res.setHeader('Content-Type','text/html; charset=utf-8')
        res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><main class="pro-content" style="padding:16px"><div id="app"></div></main><script type="module" src="/receipt-fixture.js"></script></html>')
      })
    },resolveId(id){if(id==='/receipt-fixture.js')return id},load(id){if(id==='/receipt-fixture.js')return fixture}
  }],server:{host:'127.0.0.1',port:0,hmr:false}})
  await server.listen()
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  for (const width of [1280,390]) for (const theme of ['light','dark']) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
    page.setDefaultTimeout(8000)
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/receipt-test?theme=${theme}`)
    await page.locator('input[name="skill-preview-art"]').nth(1).check()
    await page.locator('.ant-select').filter({has:page.locator('#skill-preview-scene')}).click()
    await page.getByTitle('基础实体设计').click()
    await page.getByRole('button',{name:'预览手册引用'}).click()
    await page.getByLabel('回执预览').waitFor()
    assert.match(await page.locator('.receipt-value').first().innerText(), /style_tags_en/)
    await page.getByText('响应头原值').click()
    assert.match(await page.locator('.receipt-value').last().innerText(), /X-Skill-Manifest/)
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth <= innerWidth), true)
    await page.getByRole('button',{name:'预览手册引用'}).click()
    await page.getByText(/装配失败，请重新读取选项/).waitFor()
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth <= innerWidth), true)
    await page.close()
  }
} finally {
  await browser?.close()
  await server?.close()
}
