// Run with PLAYWRIGHT_MODULE and CHROME_BIN pointing to local installations.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, defineComponent, h, ref, reactive, resolveComponent } from 'vue'
import UserTasks from '/src/modules/user-generations/index.vue'
import AdminTasks from '/src/modules/admin-generations/index.vue'
import Antd from 'ant-design-vue'
import { DialogHost, RetainedModal, RetainedDrawer } from '/src/components/dialog-presence'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import '/src/styles/modal-viewport.css'
document.documentElement.setAttribute('data-workspace-glass', '')
const Inner = defineComponent({ props:['close'], setup(props) {
  return () => h(resolveComponent('a-modal'), {open:true, title:'嵌套弹窗', footer:null, onCancel:props.close},
    () => h('div', {class:'fixture-content', style:'height:260px'}, '保留正文'))
}})
const app = createApp({setup() {
  const selected = ref(null), mode = ref('')
  const task = {id:'00000000-0000-0000-0000-000000000001', username:'test', type:'text', status:'succeeded',
    model:'test-model', delivery_status:'delivered', settlement_status:'settled', created_at:'2026-12-26T00:00:00Z'}
  const user = reactive({generationType:'', generationStatus:'', generations:[task], busy:false, selectedGeneration:null,
    formatTime:()=> '2026-12-26', formatPoints:()=> '1', publicText:v=>v})
  const admin = reactive({adminGenerationFilters:{}, adminGenerations:[task], formatTime:()=> '2026-12-26',
    formatPoints:()=> '1', api:{adminMediaDetail:async()=>({billing_details:[]})}})
  const close = () => { selected.value = null }
  return () => {
    const modal = resolveComponent('a-modal'), drawer = resolveComponent('a-drawer')
    const host = resolveComponent('DialogHost')
    const body = () => selected.value ? h('div', {class:'fixture-content',style:'height:260px'}, selected.value) : null
    return h('main', [
      ...['modal','drawer','host'].map(k => h('button', {id:k, onClick:()=>{mode.value=k;selected.value='保留正文'}}, k)),
      h(modal, {open:mode.value==='modal' && !!selected.value,title:'任务详情',footer:null,onCancel:close}, body),
      h(drawer, {open:mode.value==='drawer' && !!selected.value,title:'任务详情',onClose:close}, body),
      h(host, {open:mode.value==='host' && !!selected.value}, () => h(Inner,{close})),
      h('button', {id:'user-task', onClick:()=>{user.selectedGeneration=task}}, '用户任务'),
      h(UserTasks,{state:user}), h(AdminTasks,{state:admin})
    ])
  }
}})
app.use(Antd).component('AModal',RetainedModal).component('ADrawer',RetainedDrawer).component('DialogHost',DialogHost).mount('#app')
`
let server, browser
try {
  server = await createServer({root, configFile:false, envFile:false, logLevel:'error', plugins:[vue(), {
    name:'dialog-fixture', configureServer(server) {
      server.middlewares.use((req,res,next)=>{
        if(req.url?.split('?')[0] !== '/dialog-test') return next()
        res.setHeader('Content-Type','text/html; charset=utf-8')
        res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><div id="app"></div><script type="module" src="/dialog-fixture.js"></script></html>')
      })
    }, resolveId(id){if(id==='/dialog-fixture.js')return id}, load(id){if(id==='/dialog-fixture.js')return fixture}
  }],server:{host:'127.0.0.1',port:0,hmr:false}})
  await server.listen()
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  for (const width of [1280,390]) for (const reducedMotion of ['no-preference','reduce']) {
    const page = await browser.newPage({viewport:{width,height:900},reducedMotion})
    const errors = []
    page.on('pageerror', e => errors.push(e.message))
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/dialog-test`)
    for (const mode of ['modal','drawer','host']) {
      await page.locator('#'+mode).click()
      const content = page.locator('.fixture-content:visible')
      await content.waitFor()
      await page.waitForTimeout(260)
      const height = await content.evaluate(el => el.offsetHeight)
      assert.equal(height,260)
      await page.locator(mode === 'drawer' ? '.ant-drawer-close' : '.ant-modal-close').last().click()
      if (reducedMotion === 'no-preference') {
        const leaving = await page.locator('.fixture-content').evaluateAll(els => els.filter(el => el.isConnected).map(el => el.offsetHeight))
        assert.ok(leaving.includes(260), mode + ' lost its body during leave')
      }
      await content.waitFor({state:'hidden'})
      await page.waitForTimeout(220)
      assert.equal(await page.locator('.fixture-content').count(), 0, 'closed content retained')
    }
    for (const [open, close, body] of [
      ['#user-task', '.ant-modal-close', '.result-panel'],
      ['.task-table button[aria-label="查看任务详情"]', '.ant-drawer-close', '.task-summary'],
    ]) {
      await page.locator(open).first().click()
      await page.locator(body).waitFor()
      await page.waitForTimeout(260)
      await page.locator(close).last().click()
      if (reducedMotion === 'no-preference') {
        assert.ok(await page.locator(body).count(), body + ' disappeared before leave')
      }
      await page.locator(body).waitFor({state:'hidden'})
      await page.waitForTimeout(220)
    }
    assert.deepEqual(errors, [])
    await page.close()
    console.log(width, reducedMotion, '通过')
  }
} finally {
  await browser?.close()
  await server?.close()
}
