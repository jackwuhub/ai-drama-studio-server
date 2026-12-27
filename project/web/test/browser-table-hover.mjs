// PLAYWRIGHT_MODULE=/path/to/playwright CHROME_BIN=/path/to/chrome node test/browser-table-hover.mjs
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp, h } from 'vue'
import Antd, { ConfigProvider, Table, theme } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import TableAction from '/src/components/TableAction.vue'
const params = new URLSearchParams(location.search)
const mode = params.get('theme')
document.documentElement.dataset.theme = mode
document.documentElement.dataset.workspaceGlass = ''
const css = getComputedStyle(document.documentElement)
const color = name => css.getPropertyValue('--pro-' + name).trim()
const columns = [
  {title:'模型',dataIndex:'name',key:'name',width:180,fixed:'left'},
  {title:'类型',dataIndex:'type',key:'type',width:180},
  {title:'价格',dataIndex:'price',key:'price',width:180,sorter:(a,b)=>a.price-b.price},
  {title:'状态',dataIndex:'status',key:'status',width:180},
  {title:'操作',key:'actions',width:150,fixed:'right'}
]
const rows = ['1','2','3'].map(id=>({id,name:'模型 '+id,type:'文本',price:Number(id),status:'已完成'}))
createApp({render:()=>h(ConfigProvider, {theme:{algorithm:mode==='dark'?theme.darkAlgorithm:theme.defaultAlgorithm,
  token:{colorBgContainer:color('surface')}}}, {default:()=>
  h('main',{class:'pro-content',style:'padding:12px'}, [
    h('h2',params.get('workspace')==='admin'?'运营任务':'用户任务'),
    h(Table,{columns,dataSource:rows,rowKey:'id',pagination:false,scroll:{x:870},
      rowSelection:{selectedRowKeys:['2']}, size:'small'},
      {bodyCell:({column})=>column.key==='actions'?h(TableAction,{label:'查看详情',text:'详情',tone:'view'}):undefined})
  ])})}).use(Antd).mount('#app')
`
const server = await createServer({configFile:false, root, server:{host:'127.0.0.1',port:0}, plugins:[vue(), {
  name:'table-hover-fixture',
  resolveId(id) { if (id === '/table-hover-fixture.js') return '\0table-hover-fixture' },
  load(id) { if (id === '\0table-hover-fixture') return fixture },
  configureServer(server) {
    server.middlewares.use((req,res,next) => {
      if (req.url?.split('?')[0] !== '/table-hover-test') return next()
      res.setHeader('Content-Type','text/html')
      res.end('<div id="app"></div><script type="module" src="/table-hover-fixture.js"></script>')
    })
  },
}]})
await server.listen()
let browser
try {
  browser = await chromium.launch({executablePath:process.env.CHROME_BIN, headless:true})
  const address = server.httpServer.address()
  for (const workspace of ['user','admin']) for (const mode of ['light','dark']) for (const width of [1280,390]) {
    const page = await browser.newPage({viewport:{width,height:800}})
    await page.goto(`http://127.0.0.1:${address.port}/table-hover-test?workspace=${workspace}&theme=${mode}`)
    const rows = page.locator('.ant-table-tbody > tr.ant-table-row')
    await rows.first().waitFor()
    const colors = row => row.locator('td').evaluateAll(cells => cells.map(cell => getComputedStyle(cell).backgroundColor))
    const checkRow = async (row, token) => {
      await page.waitForFunction(({rowIndex,token})=>{
        const row = document.querySelectorAll('.ant-table-tbody > tr.ant-table-row')[rowIndex]
        const sample = document.createElement('span')
        sample.style.backgroundColor = 'var(--pro-'+token+')'
        document.body.append(sample)
        const expected = getComputedStyle(sample).backgroundColor
        sample.remove()
        const effectiveBackground = cell => {
          for (let el=cell; el; el=el.parentElement) {
            const bg=getComputedStyle(el).backgroundColor
            if (bg !== 'rgba(0, 0, 0, 0)' && bg !== 'transparent') return bg
          }
        }
        return [...row.querySelectorAll('td')].every(cell=>effectiveBackground(cell)===expected)
      },{rowIndex:row,token},{timeout:5000}).catch(async error => {
        console.error(workspace,mode,width,row,token, await rows.nth(row).evaluate(el=>({class:el.className,cells:[...el.cells].map(c=>[c.className,getComputedStyle(c).backgroundColor])})))
        throw error
      })
    }
    await checkRow(0,'surface')
    // Hover the fixed action cell directly, including when horizontally scrolled.
    const scroll = page.locator('.ant-table-content')
    await scroll.evaluate(el=>{el.scrollLeft=el.scrollWidth})
    await rows.nth(0).locator('td.ant-table-cell-fix-right').hover()
    await checkRow(0,'subtle')
    assert.equal(new Set(await colors(rows.nth(0))).size,1)
    await rows.nth(1).locator('td.ant-table-cell-fix-right').hover()
    await checkRow(1,'tint')
    assert.equal(new Set(await colors(rows.nth(1))).size,1)
    await page.mouse.move(0,0)
    await checkRow(0,'surface')
    await checkRow(1,'tint')
    await page.close()
  }
  console.log('Table hover checks passed for both workspaces, themes and viewport widths.')
} finally {
  await browser?.close()
  await server.close()
}
