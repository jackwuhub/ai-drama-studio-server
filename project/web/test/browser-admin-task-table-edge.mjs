// PLAYWRIGHT_MODULE=/path/to/playwright CHROME_BIN=/path/to/chrome node test/browser-admin-task-table-edge.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
 import { createApp, h, ref, defineComponent } from 'vue'
 import { useWorkspaceTableHeader } from '/src/layouts/workspace-table-header'
 import Antd, { ConfigProvider, theme } from 'ant-design-vue'
 import 'ant-design-vue/dist/reset.css'
 import '/src/styles/app.css'
 import '/src/styles/liquid-glass.css'
 import Page from '/src/modules/admin-generations/index.vue'
 const dark = new URL(location.href).searchParams.get('theme') === 'dark'
 document.documentElement.setAttribute('data-workspace-glass','')
 document.documentElement.setAttribute('data-theme',dark ? 'dark' : 'light')
 const task = { id:'00000000-0000-0000-0000-000000000001', username:'test-user', type:'text', status:'succeeded',
   model:'gpt-6.2-sol', delivery_status:'delivered', settlement_status:'settled', refundable:true,
   actual_charged_points:'0.000011', refunded_points:'0', created_at:'2026-12-24T10:00:00Z' }
 const state = { adminGenerationFilters:{}, adminGenerations:Array.from({length:20},(_,i)=>({...task,...(i===1 ? {delivery_status:'unconfirmed'} : {}),id:task.id.slice(0,-2)+String(i).padStart(2,'0')})),
   formatPoints:v=>v??'—', formatTime:()=> '2026-12-24 10:00:00' }
 const Layout=defineComponent({setup(){
   const content=ref(null), slot=ref(null)
   useWorkspaceTableHeader(content,slot)
   return ()=>h('div',{class:'pro-shell operator-glass'},[
     h('header',{class:'pro-header pro-header-glass'},[
       h('div',{class:'pro-header-left'},'导航'),
       h('div',{class:'workspace-column-header',ref:slot,'aria-hidden':'true',inert:true})]),
     h('div',{class:'pro-content',ref:content,style:{padding:'20px'}},[h('div',{style:{height:'180px'}}),h(Page,{state})])
   ])
 }})
 createApp({render:()=>h(ConfigProvider,{componentSize:'small',theme:{algorithm:dark?theme.darkAlgorithm:theme.defaultAlgorithm}},
   ()=>h(Layout))}).use(Antd).mount('#app')`
const html = '<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/task-edge-fixture.js"></script></html>'
let server, browser
try {
 server = await createServer({root,configFile:false,envFile:false,logLevel:'error',plugins:[vue(),{
  name:'task-edge-fixture', configureServer(server){server.middlewares.use((req,res,next)=>{
   if(req.url?.split('?')[0] !== '/task-edge-test') return next()
   res.setHeader('Content-Type','text/html; charset=utf-8'); res.end(html)
  })}, resolveId(id){if(id==='/task-edge-fixture.js')return id},load(id){if(id==='/task-edge-fixture.js')return fixture}
 }],server:{host:'127.0.0.1',port:0,hmr:false}})
 await server.listen()
 const origin='http://127.0.0.1:'+server.httpServer.address().port
 browser=await chromium.launch({executablePath:process.env.CHROME_BIN})
 for(const width of [2500,1674,1600,1280,390]) for(const appearance of ['dark','light']){
  const page=await browser.newPage({viewport:{width,height:850},reducedMotion:'reduce'})
  await page.goto(origin+'/task-edge-test?theme='+appearance)
  const content=page.locator('.task-table .ant-table-content')
  await content.waitFor()
  const statusWidths = await page.locator('.task-table thead th').evaluateAll(cells =>
    Object.fromEntries(cells.filter(cell => ['交付','账务'].includes(cell.textContent.trim()))
      .map(cell => [cell.textContent.trim(), cell.getBoundingClientRect().width])))
  assert.ok(statusWidths['交付'] <= 81 && statusWidths['账务'] <= 73, JSON.stringify(statusWidths))
  await page.locator('.delivery-tag').nth(1).focus()
  await page.getByRole('tooltip').getByText('交付待确认', {exact:true}).waitFor()
  const time=await page.locator('.task-table tbody td:first-child .number').first().evaluate(el=>({
    available:el.clientWidth, required:el.scrollWidth
  }))
  assert.ok(time.available >= time.required, `creation time must be visible in full: ${JSON.stringify(time)}`)
  // Ant transitions table backgrounds on mount. Check the settled paint.
  await page.waitForFunction(() => {
    const cell = document.querySelector('.task-table tbody td.ant-table-cell-fix-right')
    return cell && getComputedStyle(cell).backgroundColor !== 'rgba(0, 0, 0, 0)'
  })
  for(const position of ['start','middle','end']){
   await content.evaluate((el,p)=>{el.scrollLeft=p==='end'?el.scrollWidth:p==='middle'?(el.scrollWidth-el.clientWidth)/2:0},position)
   const metrics=await content.evaluate(el=>{
    const cell=el.querySelector('tbody td.ant-table-cell-fix-right')
    const table=el.querySelector('table')
    const probe=document.createElement('span'); probe.style.backgroundColor='var(--pro-surface)'; el.append(probe); const surface=getComputedStyle(probe).backgroundColor; probe.remove()
    const r=x=>({left:x.getBoundingClientRect().left,right:x.getBoundingClientRect().right,width:x.getBoundingClientRect().width})
    return {viewport:r(el),cell:r(cell),table:r(table),scroll:el.scrollLeft,scrollWidth:el.scrollWidth,
     clientWidth:el.clientWidth, surface, cellClass:cell.className, right:getComputedStyle(cell).right, background:getComputedStyle(cell).backgroundColor, rowBackground:getComputedStyle(cell.parentElement).backgroundColor, headerBackground:getComputedStyle(el.querySelector('th.ant-table-cell-fix-right')).backgroundColor}
   })
   assert.ok(Math.abs(metrics.viewport.right-metrics.cell.right)<=2,'fixed cell leaves an exposed strip')
   assert.equal(metrics.background, metrics.surface, 'fixed action cell must cover scrolling content with the workspace surface')
  }
  await page.evaluate(()=>{
    const table=document.querySelector('.task-table table')
    scrollTo(0,table.getBoundingClientRect().top+scrollY+80)
  })
  await page.waitForFunction(()=>document.querySelector('.pro-header')?.hasAttribute('data-workspace-columns-docked'))
  const dock=await page.evaluate(()=>{
    const source=document.querySelector('.task-table thead tr')
    const mirror=document.querySelector('.workspace-column-header thead tr')
    return {
      first:source.cells[0].textContent,
      mirrorFirst:mirror.cells[0].textContent,
      fixedBackground:getComputedStyle(mirror.querySelector('.ant-table-cell-fix-right')).backgroundColor,
      bodyBackground:getComputedStyle(document.querySelector('.task-table tbody .ant-table-cell-fix-right')).backgroundColor
    }
  })
  assert.equal(dock.first,'创建时间')
  assert.equal(dock.mirrorFirst,'创建时间')
  assert.equal(dock.fixedBackground,'rgba(0, 0, 0, 0)', 'docked action header must share the navigation surface')
  assert.notEqual(dock.bodyBackground,'rgba(0, 0, 0, 0)', 'fixed body cells must remain opaque')
  await page.close()
 }
} finally { await browser?.close(); await server?.close() }

console.log('Fixed action column passed at 2500/1674/1600/1280/390 widths in both themes.')
