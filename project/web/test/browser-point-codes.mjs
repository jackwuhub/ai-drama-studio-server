import { assertReadableSelectPopup } from './select-popup-assertions.mjs'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'
const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
import { createApp,h,reactive } from 'vue'
import Antd,{ConfigProvider,theme} from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '/src/styles/app.css'
import '/src/styles/liquid-glass.css'
import Points from '/src/modules/point-codes/index.vue'
import Purchase from '/src/modules/wallet/PointsPurchase.vue'
import Activation from '/src/modules/admin-activations/index.vue'
import Recharges from '/src/modules/recharges/index.vue'
const params=new URL(location.href).searchParams, dark=params.get('theme')==='dark'
document.documentElement.setAttribute('data-workspace-glass','')
document.documentElement.setAttribute('data-theme',dark?'dark':'light')
const time='2026-12-30T00:00:00Z'
const row={id:'1',code:'P-ABCDEFGHIJ',points:'12.500000',duration:'7d',status:'redeemed',created_at:time,expires_at:time,redeemed_at:time,redeemed_username:'测试用户'}
const attempt={keyFor:()=> 'test',clear:()=>{}}
const state=reactive({pointBatchAttempt:attempt,activationBatchAttempt:attempt,activationDuration:'1d',operatorCodes:[],busy:false,
 formatPoints:v=>v,explain:e=>e.message,loadOperatorCodes:async()=>{},chooseTab:()=>{},
 api:{pointCodes:async()=>({items:[row,{...row,id:'2',code:'P-LONGNAME',redeemed_username:'g598193361_very_long_redeemer_username'}]}),createPointCodes:async()=>{throw Error('很长的错误提示，请检查积分面额和生成数量。'.repeat(8))},
 redeemPoints:async()=>({points:'12.5'}),rechargePackages:async()=>({items:[]})}})
const Page=params.get('page')==='purchase'?Purchase:params.get('page')==='activation'?Activation:params.get('page')==='recharges'?Recharges:Points
if(Page===Recharges) Object.assign(state,{
 paymentHistoryAvailable:true,paymentEnabled:false,rechargeFilters:{},rechargeSubmittedFilters:{},
 rechargeRows:[{id:'r1',username:'测试用户',source:'point_code_recharge',points:'12.5',created_at:time,external_reference:'code-id'}],
 applyRechargeFilters:async()=>{state.rechargeSubmittedFilters={}},formatTime:v=>v,
 paymentApi:async()=>({adminPaymentOrders:async()=>({items:[]})}),
 api:{...state.api,adminRechargeSummary:async()=>({points:'12.5',paid_amount:'0.00'}),pointCode:async()=>({code:'P-ABCDEFGHIJ'})}
})
if(Page===Purchase) Object.assign(state,{currentTab:'购买积分',paymentEnabled:false})
createApp({render:()=>h(ConfigProvider,{componentSize:'small',theme:{algorithm:dark?theme.darkAlgorithm:theme.defaultAlgorithm}},()=>h(Page,{state}))}).use(Antd).mount('#app')
`
let server,browser
try {
 server=await createServer({root,configFile:false,envFile:false,logLevel:'error',plugins:[vue(),{
  name:'point-fixture',configureServer(server){server.middlewares.use((req,res,next)=>{
   if(req.url?.split('?')[0]!=='/point-test')return next()
   res.setHeader('Content-Type','text/html; charset=utf-8')
   res.end('<!doctype html><html><meta name="viewport" content="width=device-width,initial-scale=1"><main class="pro-content"><div id="app"></div></main><script type="module" src="/point-fixture.js"></script></html>')
  })},resolveId:id=>id==='/point-fixture.js'?id:undefined,load:id=>id==='/point-fixture.js'?fixture:undefined
 }],server:{host:'127.0.0.1',port:0,hmr:false}})
 await server.listen()
 browser=await chromium.launch({executablePath:process.env.CHROME_BIN,headless:true})
 for(const width of [1280,390]) for(const theme of ['light','dark']){
  const page=await browser.newPage({viewport:{width,height:900},reducedMotion:'reduce'})
  const go=async name=>page.goto(`http://127.0.0.1:${server.httpServer.address().port}/point-test?theme=${theme}&page=${name}`)
  await go('points')
  await page.getByText('P-ABCDEFGHIJ').waitFor()
  const redeemer = page.locator('.redeemer-name').last()
  await redeemer.scrollIntoViewIfNeeded()
  assert.equal(await redeemer.getAttribute('title'),'g598193361_very_long_redeemer_username')
  const nameStyle = await redeemer.evaluate(el=>({whiteSpace:getComputedStyle(el).whiteSpace,overflow:getComputedStyle(el).textOverflow,width:el.clientWidth,scroll:el.scrollWidth}))
  assert.equal(nameStyle.whiteSpace,'nowrap')
  assert.equal(nameStyle.overflow,'ellipsis')
  assert.ok(nameStyle.width >= 120 && nameStyle.scroll > nameStyle.width)
  assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))

  await page.locator('.ant-select').first().click()
  await assertReadableSelectPopup(page)
  await page.keyboard.press('Escape')
  await page.getByRole('button',{name:'生成兑换码'}).click()
  await page.getByPlaceholder('最多六位小数').fill('12.5')
  await page.locator('.ant-modal-footer .ant-btn-primary').click()
  await page.getByText('很长的错误提示',{exact:false}).first().waitFor()
  assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
  await go('activation')
  await page.getByRole('button',{name:'生成激活码'}).click()
  await page.getByText('生成数量',{exact:true}).waitFor()
  await go('purchase')
  await page.getByRole('button',{name:'兑换积分'}).click()
  await page.getByPlaceholder('请输入充值码').fill('P-ABCDEFGHIJ')
  await page.locator('.ant-modal-footer .ant-btn-primary').click()
  await page.getByText('兑换积分',{exact:true}).first().waitFor()
  await go('recharges')
  await page.getByText('充值码兑换',{exact:true}).first().waitFor()
  await page.getByRole('button',{name:'详情'}).first().click()
  await page.getByRole('button',{name:'查看兑换码'}).click()
  await page.getByText('P-ABCDEFGHIJ',{exact:true}).waitFor()
  await page.close()
 }
 console.log('Point code UI verified at 1280/390, light/dark.')
} finally {await browser?.close();await server?.close()}
