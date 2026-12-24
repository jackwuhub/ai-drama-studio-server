// Opt in: PLAYWRIGHT_MODULE=/absolute/path/to/playwright CHROME_BIN=/absolute/path/to/chromium node test/browser-motion.mjs
// Runs the real Vue app with deterministic HTTP fixtures; never forwards API calls.
import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { createServer } from 'vite'
import { createMockApi } from './fixtures/mock.ts'

const { PLAYWRIGHT_MODULE = 'playwright', CHROME_BIN, BROWSER_MOTION_CASE, FLOW_LAYOUT_ONLY, FLOW_SCREENSHOT_DIR } = process.env
const { chromium } = createRequire(import.meta.url)(PLAYWRIGHT_MODULE)
const root = fileURLToPath(new URL('../', import.meta.url))
const WAAPI = ['workspace-surface', 'workspace-content']
const waitingAttr = 'data-workspace-reveal-waiting'
const packageFixture = { id: 'fixture-pack', name: '测试积分套餐', points: 100, basePriceFen: 100, markupBps: 0, priceFen: 100, sort: 0, enabled: true }
const modelFixture = { id: 'motion-model', offering_id: 'motion-offering', name: '测试图像模型', capability: 'image_generation', parameters: {}, price: { unit: 'request', rule: '1 积分 / 次' } }
const empty = { items: [], next_cursor: '' }

const userViews = [
  ['工作台概览', '.creator-overview'],
  ['生成任务', '.generations-page'],
  ['可用模型目录', '.public-catalog .catalog-card', modelFixture.name],
  ['平台 API Key', '.ant-card', '我的 Key'],
  ['充值', '.points-purchase .package-grid'],
  ['充值记录', '.purchase-records'],
  ['积分明细', '.wallet-history'],
  ['分享关系', '.invite-layout'],
  ['账户设置', '.account-overview'],
]
const adminViews = [
  ['运营总览', '.ops-dashboard'],
  ['积分套餐', '.ant-card', packageFixture.name],
  ['充值管理', '.ant-card', '管理积分套餐'],
  ['用户管理', '.ant-card', '用户列表'],
  ['邀请关系', '.referral-panel'],
  ['激活码', '.ant-card', '激活码'],
  ['模型配置', '.model-config'],
  ['Skill 工作台', '.catalog-toolbar'],
  ['任务执行查看', '.task-card'],
  ['账户设置', '.account-overview'],
]

const shell = selector => [selector, 'workspace-surface']
const block = selector => [selector, 'workspace-content']
const tableCard = (card = '.ant-card') => [shell(card), block(`${card} .ant-card-head`), block(`${card} .ant-table-wrapper`)]
const pageTargets = {
  user: {
    '工作台概览': [shell('.summary-card'), block('.summary-card .summary-title'), block('.summary-card .summary-value'), shell('.usage-card'), block('.usage-card .ant-card-head'), shell('.recent-section'), block('.recent-section .ant-card-head'), block('.recent-section .ant-card-body')],
    '生成任务': [shell('.task-filters'), ...tableCard('.task-card'), block('.task-toolbar')],
    '可用模型目录': [shell('.catalog-controls'), block('.catalog-controls-title'), block('.model-toolbar'), shell('.catalog-card'), block('.catalog-card .model-header'), block('.catalog-card .price-panel')],
    '平台 API Key': tableCard(),
    '充值': [shell('.points-purchase'), block('.points-purchase .ant-card-head'), block('.purchase-note'), shell('.package-option'), block('.package-name'), block('.package-breakdown')],
    '充值记录': tableCard('.purchase-records'),
    '积分明细': [shell('.wallet-usage'), block('.points-bar'), block('.points-legend'), ...tableCard('.wallet-history'), block('.wallet-history .filter-form')],
    '分享关系': [shell('.invite-create-card'), block('.invite-create-card .ant-card-body'), ...tableCard('.invite-history')],
    '账户设置': [shell('.ant-card'), block('.ant-card-body'), shell('.profile-card'), block('.profile-card .ant-card-head'), block('.profile-card .ant-card-body')],
  },
  admin: {
    '运营总览': [shell('.queue-block'), block('.queue-block .section-heading'), block('.queue-chart-slot'), shell('.pressure-card'), block('.pressure-active')],
    '积分套餐': tableCard(),
    '充值管理': tableCard(),
    '用户管理': tableCard(),
    '邀请关系': [shell('.referral-filters'), block('.referral-filters .filter-form')],
    '激活码': tableCard(),
    '模型配置': [...tableCard('.model-card'), block('.model-card .ant-tabs-nav'), block('.model-filters')],
    '任务执行查看': [...tableCard('.task-card'), block('.task-note'), block('.task-card .filter-form')],
    '账户设置': [shell('.profile-card'), block('.profile-card .ant-card-head'), block('.profile-card .ant-card-body')],
  },
}

function fixtureRoutes(domain) {
  const api = createMockApi(domain)
  const token = `browser-motion-${domain}`
  api.setToken(token)
  const session = { access_token: token, browser_session: token, expires_in: 900 }
  const prefix = domain === 'admin' ? '/admin' : ''
  const gets = {
    '/payments/status': () => ({ enabled: true }),
    [`${prefix}/me`]: () => api.me(),
    '/wallet': () => api.wallet(),
    '/wallet/consumption': q => api.consumption(q.get('cursor') ?? '', q.get('type') ?? ''),
    '/me/overview': q => api.userOverview(+q.get('days'), q.get('timezone')),
    '/me/usage-dashboard': q => api.usageDashboard(q.get('window'), q.get('key_id') ?? ''),
    '/generations': q => api.generations(q.get('type') ?? '', q.get('cursor') ?? '', q.get('status') ?? '', q.get('download_available') === 'true', +(q.get('limit') ?? 20), undefined, { includeSummary: q.get('include_summary') === 'true' }),
    '/models': () => ({ items: [modelFixture] }),
    '/api-keys': () => api.keys(),
    '/invite-codes': () => api.inviteCodes(),
    '/referrals': () => api.referrals(),
    '/me/activation': () => api.membership(),
    '/me/activation-codes': () => api.redemptions(),
    '/me/recharge-packages': () => ({ items: [packageFixture] }),
    '/me/payment-orders': () => empty,
    '/wallet/recharges': () => empty,
    '/admin/payment-packages': () => ({ items: [packageFixture] }),
    '/admin/payment-orders': () => empty,
    '/admin/recharges': () => api.adminRecharges(),
    '/admin/referrals': () => api.adminReferrals(),
    '/admin/users': () => api.adminUsers(),
    '/admin/activation-codes': () => api.operatorCodes(),
    '/admin/skill-catalog': () => api.skillCatalog(),
    '/admin/skill-catalog/previews/art.mock_landscape': () => api.skillCatalogPreview('/api/v1/admin/skill-catalog/previews/art.mock_landscape'),
    '/admin/skill-runs': () => api.skillRuns(),
     '/admin/generations': () => api.adminGenerations(),
    '/admin/overview/live': async () => {
      const live = await api.adminOverviewLive()
      if (!FLOW_LAYOUT_ONLY) return live
       return { ...live, queue: { ...live.queue, reserved: 3, submitting: 5, queued: 12, running: 46, submit_unknown: 2,
           flow_submitting: 5, flow_running: 46, flow_submit_unknown: 2, flow_billing_ready: 1, flow_settling: 1,
           billing_awaiting_bill: 7, billing_awaiting_evidence: 8, billing_pending: 3 } }
    },
    '/admin/overview/history': q => api.adminOverviewHistory(+q.get('days')),
    '/admin/overview/ai-pressure': () => api.adminOverviewAiPressure(),
    '/admin/overview/recent-tasks': () => empty,
    '/admin/upstream/models': () => api.upstreamModels(),
    '/admin/upstream/models/changes': () => api.upstreamModelChanges(),
    '/admin/upstream/models/offerings': () => api.upstreamOfferings(),
    '/admin/upstream/models/snapshots/snapshot-demo': () => api.upstreamModelCatalog('snapshot-demo'),
    '/admin/upstream/models/visibility': () => api.upstreamModelVisibility(),
    '/admin/upstream/channels': () => api.upstreamChannels(),
  }
  return { prefix, session, token, gets }
}

async function addMotionRecorder(context) {
  await context.addInitScript(() => {
    const nativeAnimate = Element.prototype.animate
    window.browserMotion = []
    window.motionByElement = new WeakMap()
    Element.prototype.animate = function (...args) {
      const animation = Reflect.apply(nativeAnimate, this, args)
      const element = this
      if (element.closest('.pro-page-sections')) {
        // The app can assign the WAAPI id immediately after animate() returns.
        queueMicrotask(() => {
          const record = {
            id: animation.id,
            target: element.className,
            skillCategoryNav: element.matches('[data-workspace-reveal="tab-strip"] > .ant-tabs-nav'),
            inReferralMap: !!element.closest('.referral-map-surface'),
            referralGraphReady: !!element.closest('.referral-map-surface')?.querySelector('.map-platform'),
            inWalletUsage: !!element.closest('.wallet-usage'),
            inWalletHistory: !!element.closest('.wallet-history'),
            frames: animation.effect.getKeyframes().map(({ opacity, translate, transform, computedOffset }) => ({ opacity, translate, transform, computedOffset })),
            delay: animation.effect.getTiming().delay,
            duration: animation.effect.getTiming().duration,
          }
          window.browserMotion.push(record)
          const records = window.motionByElement.get(element) ?? []
          records.push(record)
          window.motionByElement.set(element, records)
        })
      }
      return animation
    }
  })
}

async function nextPaint(page) {
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
}

async function motionLog(page) {
  return page.evaluate(ids => window.browserMotion.filter(record => ids.includes(record.id)), WAAPI)
}

async function finishVisibleMotion(page) {
  await page.waitForFunction(ids => document.getAnimations().every(a => !ids.includes(a.id) || (!a.pending && a.playState !== 'running')), WAAPI)
}

async function navigate(page, name) {
  if (name === '账户设置') {
    await page.locator('.pro-user-menu').hover()
    await page.locator('[role="menuitem"]').filter({ hasText: name }).click()
    return
  }
  const toggle = page.getByRole('button', { name: '切换导航' })
  if (await toggle.isVisible()) await toggle.click()
  await page.locator('.pro-nav [role="menuitem"]').filter({ hasText: new RegExp(`^\\s*${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\s*$`) }).click()
}

async function assertWallet(page, calls, reduced) {
  const usage = page.locator('.wallet-usage')
  const history = page.locator('.wallet-history')
  await usage.locator('.points-segment').first().waitFor({ state: 'visible' })
  const showHistory = () => history.evaluate(el => window.scrollTo({ top: window.scrollY + el.getBoundingClientRect().top - 150, behavior: 'instant' }))
  if (!reduced) await page.waitForFunction(() => window.browserMotion.some(a => a.inWalletUsage && a.id === 'workspace-content'))
  await showHistory()
  await nextPaint(page)
  if (!reduced) {
    await page.waitForFunction(() => window.browserMotion.some(a => a.inWalletHistory && a.id === 'workspace-content'))
    const records = await motionLog(page)
    for (const [flag, className] of [['inWalletUsage', 'wallet-usage'], ['inWalletHistory', 'wallet-history']]) {
      const animations = records.filter(record => record[flag])
      const shell = animations.filter(record => record.id === 'workspace-surface')
      const content = animations.filter(record => record.id === 'workspace-content')
      assert.equal(shell.length, 1, `${className} should settle once as a single shell`)
      assert.match(shell[0].target, new RegExp(`\\b${className}\\b`))
      assert.equal(shell[0].duration, 320)
      const opaqueAt = shell[0].frames.find(frame => Number(frame.opacity) === 1).computedOffset * shell[0].duration
      assert.equal(opaqueAt, 80)
      assert.ok(content.length >= 2, `${className} has distinct reading blocks`)
      for (const [position, block] of content.entries()) {
        assert.equal(block.duration, 220)
        const relativeDelay = block.delay - shell[0].delay
        assert.equal(relativeDelay, 90 + position * 55)
        assert.ok(relativeDelay >= opaqueAt && relativeDelay < shell[0].duration, `${className} contents start while the fully opaque shell is still moving`)
      }
    }
  }
  // Bring the query controls into view before checking for replay.
  await history.locator('.ant-table-wrapper').evaluate(el => el.scrollIntoView({ block: 'center', behavior: 'instant' }))
  await nextPaint(page)
  await finishVisibleMotion(page)
  const before = (await motionLog(page)).length
  const requestCount = calls.filter(path => path === '/wallet/consumption').length
  await history.locator('.ant-form-item').filter({ hasText: '任务类型' }).locator('.ant-select-selector').click()
  await page.locator('.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option').getByText('视频', { exact: true }).click()
  await history.locator('button[type="submit"]').click()
  await history.getByText('暂无消耗记录').waitFor()
  assert.equal(calls.filter(path => path === '/wallet/consumption').length, requestCount + 1, 'wallet filter submits a second fixture request')
  const billing = history.getByRole('button', { name: '计费说明' })
  await billing.click()
  await history.locator('#wallet-billing-info').waitFor({ state: 'visible' })
  await billing.click()
  await history.locator('#wallet-billing-info').waitFor({ state: 'hidden' })
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'instant' }))
  await nextPaint(page)
  await showHistory()
  await nextPaint(page)
  assert.equal((await motionLog(page)).length, before, 'query, disclosure and scroll round trip must not replay wallet entrance')
}

async function assertCatalogRefresh(page, responseGate, reduced) {
  const cards = page.locator('.public-catalog .catalog-card')
  const card = cards.first()
  const modelName = card.getByText(modelFixture.name, { exact: true })
  if (!reduced) await page.waitForFunction(() => window.browserMotion.some(a => a.id === 'workspace-surface' && a.target.includes('catalog-card')))
  await finishVisibleMotion(page)
  const before = (await motionLog(page)).length
  await page.locator('.catalog-controls button').filter({ hasText: /刷新目录/ }).click()
  try {
    await responseGate.started
    await nextPaint(page)
    assert.ok(await modelName.isVisible(), 'old catalog card stays mounted while the response is pending')
    assert.equal(await card.evaluate(el => getComputedStyle(el).opacity), '1')
  } finally { responseGate.release() }
  await cards.filter({ hasText: '刷新后新增模型' }).waitFor()
  const search = page.getByPlaceholder('搜索模型、ID 或协议')
  await search.fill('no-matching-fixture-model')
  await page.getByText('没有匹配的模型').waitFor()
  await search.fill('')
  await modelName.waitFor()
  await nextPaint(page)
  assert.equal((await motionLog(page)).length, before, 'refresh and filtering must not restart collection entrances')
}

async function assertLivePolling(page, calls) {
  await finishVisibleMotion(page)
  const count = calls.filter(path => path === '/admin/overview/live').length
  const before = (await motionLog(page)).length
  await page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/admin/overview/live' && response.ok())
  await nextPaint(page)
  assert.ok(calls.filter(path => path === '/admin/overview/live').length > count)
  assert.equal((await motionLog(page)).length, before, 'background polling must not replay any visible card')
}

async function assertPreferenceChange(page) {
  await page.evaluate(ids => {
    // Hold the next page's entrance in progress so the media change always
    // exercises actual cancellation, even on a busy test runner.
    const animate = Element.prototype.animate
    Element.prototype.animate = function (...args) {
      const animation = animate.apply(this, args)
      queueMicrotask(() => { if (ids.includes(animation.id) && animation.playState === 'running') animation.pause() })
      return animation
    }
  }, WAAPI)
  await navigate(page, '积分明细')
  await page.waitForFunction(ids => document.getAnimations().some(a => ids.includes(a.id) && a.playState === 'paused'), WAAPI)
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.waitForFunction(({ ids, waiting }) => !document.querySelector(`[${waiting}]`) && document.getAnimations().every(a => !ids.includes(a.id)), { ids: WAAPI, waiting: waitingAttr })
  const before = (await motionLog(page)).length
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await page.locator('.wallet-history').evaluate(el => el.scrollIntoView({ block: 'center', behavior: 'instant' }))
  await nextPaint(page)
  assert.equal((await motionLog(page)).length, before, 'switching preferences back must not hide already rendered content')
  console.log('ok user 390 live reduced-motion change and cancellation')
}

async function assertSkillEntrance(page, mark, reduced) {
  const card = '.skill-workbench-card'
  const catalog = `${card} .catalog-card`
  await assertTargets(page, [
    [card, 'workspace-surface'], [`${card} [aria-label="Skill 工作台视图"] > .ant-tabs-nav`, 'workspace-content'],
    [`${card} .catalog-toolbar`, 'workspace-content'], [`${card} [data-workspace-reveal="tab-strip"] > .ant-tabs-nav`, 'workspace-surface'],
    [`${card} .catalog-description`, 'workspace-surface'], [catalog, 'workspace-surface'],
    [`${catalog} h3`, 'workspace-content'], [`${catalog} .catalog-preview`, 'workspace-content'],
    [`${catalog} .catalog-details`, 'workspace-content'], [`${catalog} .catalog-actions`, 'workspace-content'],
  ], reduced)
  assert.equal((await motionLog(page)).slice(mark).filter(a => a.skillCategoryNav).length, reduced ? 0 : 1)
}

async function assertTargets(page, targets, reduced) {
  for (const [selector, id] of targets) {
    const target = page.locator(`.pro-page-sections ${selector}`).first()
    await target.waitFor({ state: 'visible' })
    if (!(await target.evaluate((el, id) => window.motionByElement.get(el)?.some(a => a.id === id), id))) {
      await target.evaluate(el => el.scrollIntoView({ block: 'center', behavior: 'instant' }))
      await nextPaint(page)
      if (!reduced) {
        try {
          await page.waitForFunction(({ selector, id }) => window.motionByElement.get(document.querySelector(`.pro-page-sections ${selector}`))?.some(a => a.id === id), { selector, id })
        } catch (error) { throw new Error(`Missing ${id} on ${selector}`, { cause: error }) }
      }
    }
    assert.equal(await target.evaluate((el, id) => (window.motionByElement.get(el) ?? []).filter(a => a.id === id).length, id), reduced ? 0 : 1, selector)
  }
}

async function assertReferralEntrance(page, mark, reduced) {
  const map = page.locator('.referral-map-surface')
  await map.locator('.map-platform').waitFor({ state: 'attached' })
  await map.evaluate(el => window.scrollTo({ top: window.scrollY + el.getBoundingClientRect().top - 110, behavior: 'instant' }))
  if (!reduced) await page.waitForFunction(() => window.browserMotion.some(a => a.inReferralMap && /map-viewport/.test(a.target)))
  await finishVisibleMotion(page)
  const records = (await motionLog(page)).slice(mark).filter(a => a.inReferralMap)
  assert.equal(records.length, reduced ? 0 : 4)
  if (!reduced) {
    assert.deepEqual(records.map(a => a.id), ['workspace-surface', 'workspace-content', 'workspace-content', 'workspace-content'])
    for (const [index, name] of ['referral-map-surface', 'ant-card-head', 'map-toolbar', 'map-viewport'].entries()) {
      assert.match(records[index].target, new RegExp(`\\b${name}\\b`))
      assert.ok(records[index].referralGraphReady, 'do not animate a canvas that is still loading')
    }
  }
  const res = page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/admin/referrals' && response.ok())
  await page.locator('.referral-query').click()
  await res
  await page.locator('.referral-map-surface .map-platform').waitFor({ state: 'attached' })
  await nextPaint(page)
  assert.equal((await motionLog(page)).slice(mark).filter(a => a.inReferralMap).length, records.length, 'later queries must not replay the graph entrance')
}

async function checkWorkspace(browser, origin, domain, viewport, reduced) {
  const context = await browser.newContext({ viewport, reducedMotion: reduced ? 'reduce' : 'no-preference', serviceWorkers: 'block', timezoneId: 'Asia/Shanghai' })
  const { prefix, session, token, gets } = fixtureRoutes(domain)
  const unexpected = [], calls = [], pageErrors = []
  const refreshStarted = Promise.withResolvers()
  const refreshResponse = Promise.withResolvers()
  const catalogRefresh = { started: refreshStarted.promise, release: refreshResponse.resolve }
  let modelReads = 0
  let flowRunning = 46
  let flowUnavailable = false
  const deferredFirstReads = new Map([['/admin/referrals', '.referral-map-surface'], ['/admin/skill-catalog', '.catalog-toolbar']])
  try {
    await addMotionRecorder(context)
    await context.route('**/*', async route => {
      const { origin: targetOrigin, pathname, searchParams } = new URL(route.request().url())
      const method = route.request().method()
      try {
        // This page requests public upstream statistics directly. Fulfill it locally;
        // CORS would otherwise prevent the app from reading the stub response.
        if (targetOrigin === 'https://www.aicost.me' && pathname === '/api/public/model-stats/hourly' && method === 'GET') {
          return await route.fulfill({ headers: { 'access-control-allow-origin': origin }, json: { success: true, data: { window_minutes: 1440, models: [] } } })
        }
        if (targetOrigin === origin) {
          if (!pathname.startsWith('/api/v1/') && !/^\/v1(?:beta)?\//.test(pathname)) return await route.continue()
          const path = pathname.slice('/api/v1'.length)
          calls.push(path)
          if (path === `${prefix}/auth/browser/refresh` && method === 'POST') {
            return await route.fulfill({ status: 401, json: { error: { message: 'Not signed in' } } })
          }
          if (path === `${prefix}/auth/browser/login` && method === 'POST') {
            assert.deepEqual(route.request().postDataJSON(), { account: 'motion_fixture', password: 'FixturePass7' })
            return await route.fulfill({ json: session })
          }
          const stub = Object.hasOwn(gets, path) && gets[path]
          if (method === 'GET' && stub && (path === '/payments/status' || route.request().headers().authorization === `Bearer ${token}`)) {
            let payload = await stub(searchParams)
            if (FLOW_LAYOUT_ONLY && path === '/admin/overview/live') {
              if (flowUnavailable) payload.queue = null
              else payload.queue.flow_running = flowRunning
            }
            const pendingView = deferredFirstReads.get(path)
            if (pendingView) {
              deferredFirstReads.delete(path)
              await page.locator(pendingView).waitFor({ state: 'visible' })
              await nextPaint(page)
            }
            if (path === '/models') {
              modelReads++
              // Ensure the first API batch arrives after the route has painted.
              if (modelReads === 1) await new Promise(resolve => setTimeout(resolve, 350))
              if (modelReads === 2) {
                refreshStarted.resolve()
                await refreshResponse.promise
                payload = { items: [modelFixture, { ...modelFixture, id: 'new-model', offering_id: 'new-offering', name: '刷新后新增模型' }] }
              }
            }
            if (payload instanceof Blob) return await route.fulfill({ contentType: payload.type, body: Buffer.from(await payload.arrayBuffer()) })
            return await route.fulfill({ json: payload })
          }
        }
        unexpected.push(`${method} ${targetOrigin}${pathname}`)
        await route.abort('blockedbyclient')
      } catch (error) {
        unexpected.push(`${method} ${targetOrigin}${pathname}: ${error.message}`)
        await route.abort('failed')
      }
    })
    const page = await context.newPage()
    page.setDefaultTimeout(12_000)
    page.on('pageerror', error => pageErrors.push(error.message))
    await page.goto(`${origin}${prefix}/`, { waitUntil: 'domcontentloaded' })
    await page.getByPlaceholder('请输入账号').fill('motion_fixture')
    await page.locator('input[autocomplete="current-password"]').fill('FixturePass7')
    await page.getByRole('button', { name: '登录工作空间' }).click()
    if (FLOW_LAYOUT_ONLY) {
      const flow = page.locator('.live-flow')
      await flow.waitFor({ state: 'visible' })
      const sider = page.locator('.pro-sider')
      const toggle = page.getByRole('button', { name: '切换导航' })
      await page.setViewportSize({ width: 1100, height: 900 })
      await page.mouse.move(500, 20)
      await sider.waitFor({ state: 'visible' })
      const sidebarWidth = await sider.evaluate(el => el.getBoundingClientRect().width)
      assert.ok(sidebarWidth > 200, 'desktop keeps the full menu at intermediate widths')
      assert.equal(await toggle.isVisible(), false)
      const mainLeft = await page.locator('.pro-main').evaluate(el => el.getBoundingClientRect().left)
      await sider.hover({ position: { x: 25, y: 30 } })
      assert.equal(await sider.evaluate(el => el.getBoundingClientRect().width), sidebarWidth)
      assert.equal(await page.locator('.pro-main').evaluate(el => el.getBoundingClientRect().left), mainLeft)
      await page.mouse.move(500, 20)
      assert.equal(await sider.evaluate(el => el.getBoundingClientRect().width), sidebarWidth)
      await page.setViewportSize({ width: 850, height: 900 })
      await sider.waitFor({ state: 'hidden' })
      await toggle.click()
      await sider.waitFor({ state: 'visible' })
      await page.keyboard.press('Escape')
      await sider.waitFor({ state: 'hidden' })
      await page.locator('.ops-dashboard').waitFor({ state: 'visible' })
      await page.locator('.queue-chart-slot .chart-stage').waitFor()
      assert.equal(await page.locator('.queue-block').getByRole('button').count(), 1, 'only the statistics help button remains')
      assert.equal(await page.getByText(/等待出站|平台限流|查看排队任务/).count(), 0)
      assert.equal(await page.getByRole('button', { name: /待响应证据/ }).count(), 0)
      await finishVisibleMotion(page)
      const pending = flow.locator('svg:visible [data-node="submit_unknown"]')
      const nodeHelp = page.locator('.flow-tooltip').filter({ hasText: '只查原单，不重复提交' })
      const runningCount = flow.locator('svg:visible [data-node="running"] .node-count')
      await runningCount.getByText('46', { exact: true }).waitFor()
      assert.equal(await flow.locator('svg:visible .node-count').count(), 5)
      assert.equal(await flow.locator('[data-edge="worker-settled"], .node-count-rise').count(), 0)
      const litEdges = flow.locator('svg:visible .branch-light')
      const assertFlowLights = async () => {
        assert.deepEqual(await litEdges.evaluateAll(paths => paths.map(path => path.parentElement.dataset.edge).sort()),
          ['review-result', 'run-result', 'settling-settled', 'submit-direct', 'sync-result'])
        assert.deepEqual(await litEdges.evaluateAll(paths => paths.map(path => getComputedStyle(path).display)),
          Array(5).fill(reduced ? 'none' : 'inline'))
      }
      await assertFlowLights()
      flowRunning = 47
      await runningCount.getByText('47', { exact: true }).waitFor()
      const riseAnimation = await runningCount.evaluate(node => getComputedStyle(node).animationName)
      assert.match(riseAnimation, reduced ? /^none$/ : /^task-count-rise(?:-|$)/)
      await flow.locator('svg:visible .node-count-rise').waitFor({ state: 'detached' })
      flowRunning = 46
      await runningCount.getByText('46', { exact: true }).waitFor()
      assert.equal(await runningCount.evaluate(node => getComputedStyle(node).animationName), 'none')
      await pending.locator('.node-marker').hover()
      await nodeHelp.waitFor({ state: 'visible' })
      await pending.locator('.node-marker').click()
      assert.equal(await pending.evaluate(node => document.activeElement === node), false, 'mouse clicks do not focus flow nodes')
      await page.mouse.move(2, 2)
      await nodeHelp.waitFor({ state: 'hidden' })
      await pending.focus()
      await nodeHelp.waitFor({ state: 'visible' })
      await page.keyboard.press('Escape')
      await nodeHelp.waitFor({ state: 'hidden' })
      assert.equal(await flow.getByRole('button').count(), 0, 'the flow has no test-data controls')
      const measure = () => flow.evaluate(el => {
        const bounds = el.getBoundingClientRect()
        const grid = el.parentElement.getBoundingClientRect()
        const svg = [...el.querySelectorAll('svg')].find(node => getComputedStyle(node).display !== 'none')
        const visible = [...svg.querySelectorAll('.node-label, .node-count, .lane, .handoff-note')]
        const captions = [...svg.querySelectorAll('.edge-caption')]
        const handoff = svg.querySelector('[data-edge="async-handoff"] .branch-line')
        const data = svg.getBoundingClientRect()
        const routes = [...svg.querySelectorAll('[data-edge] .branch-line')].map(path => {
          const length = path.getTotalLength()
          const steps = Math.ceil(length / 3)
          const points = Array.from({ length: steps + 1 }, (_, i) => path.getPointAtLength(length * i / steps))
           return { id: path.parentElement.dataset.edge, segments: points.slice(1).flatMap((end, i) => {
             const start = points[i]
             // Sampling across an SVG move-only gap jumps farther than the step length.
             return Math.hypot(end.x - start.x, end.y - start.y) <= 3.1 ? [[start, end]] : []
           }) }
        })
        const orient = (a, b, c) => (b.x - a.x) * (c.y - a.y) - (b.y - a.y) * (c.x - a.x)
        const crosses = ([a, b], [c, d]) => orient(a, b, c) * orient(a, b, d) < 0 && orient(c, d, a) * orient(c, d, b) < 0
        return {
          height: bounds.height,
          diagramWidth: data.width,
          crossings: routes.flatMap((route, i) => routes.slice(i + 1).filter(other => route.segments.some(a => other.segments.some(b => crosses(a, b))))
            .map(other => `${route.id} / ${other.id}`)),
          overflow: el.scrollWidth - el.clientWidth,
          overlaps: [...visible, ...captions].flatMap((node, index, labels) => {
            const a = node.getBoundingClientRect()
            return labels.slice(index + 1).filter(other => {
              const b = other.getBoundingClientRect()
              return Math.min(a.right, b.right) - Math.max(a.left, b.left) > 1 && Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > 1
            }).map(other => `${node.textContent} / ${other.textContent}`)
          }),
          outside: bounds.right > grid.right + 1 || bounds.left < grid.left - 1,
          gridInset: Math.abs(bounds.right - grid.right),
          sharesHostRow: Math.abs(bounds.top - el.previousElementSibling.getBoundingClientRect().top) <= 1,
          columns: getComputedStyle(el.parentElement).gridTemplateColumns.split(' ').length,
          viewportOverflow: Math.max(0, bounds.right - innerWidth),
          lineHeight: getComputedStyle(handoff).strokeWidth,
          clipped: [...visible, ...captions].some(node => {
            const b = node.getBoundingClientRect()
            return b.left < data.left - 1 || b.right > data.right + 1 || b.top < data.top - 1 || b.bottom > data.bottom + 1
          }),
          nodeCount: svg.querySelectorAll('[data-node]').length,
          captionCount: captions.length,
          uncaptionedEdges: [...svg.querySelectorAll('[data-edge]:not(:has(.edge-caption))')].map(el => el.dataset.edge),
          edgeCount: svg.querySelectorAll('[data-edge]').length,
          layout: svg.getAttribute('class'),
          smallestLabel: Math.min(...visible.map(node => node.getBoundingClientRect().height)),
        }
      })
      for (const width of [1440, 1280, 1024, 768, 480, 390, 320]) {
        await page.setViewportSize({ width, height: 900 })
        await nextPaint(page)
        const layout = await measure()
        const queueLayout = await page.locator('.queue-block').evaluate(card => {
          const bounds = card.getBoundingClientRect()
          const pressure = card.nextElementSibling.getBoundingClientRect()
           const footer = card.querySelector('.queue-exceptions, .queue-workers').getBoundingClientRect()
           return { paired: Math.abs(bounds.top - pressure.top) < 1, bottomDelta: Math.abs(bounds.bottom - pressure.bottom), bottomGap: bounds.bottom - footer.bottom }
        })
        if (queueLayout.paired) assert.ok(queueLayout.bottomDelta < 1, `${width}: live cards must share the same bottom edge`)
        assert.ok(queueLayout.bottomGap <= 17, `${width}: the queue chart should consume spare card height`)
        assert.ok(layout.height <= 420, `${width}: ${JSON.stringify(layout)}`)
        assert.ok(layout.overflow <= 1 && !layout.overlaps.length && !layout.clipped && !layout.outside && layout.viewportOverflow <= 1, `${width}: ${JSON.stringify(layout)}`)
        assert.equal(layout.nodeCount, 9)
        assert.equal(layout.edgeCount, 12)
        if (layout.layout === 'flow-compact') assert.deepEqual(layout.crossings, [], `${width}: compact routes must not cross`)
        assert.equal(layout.captionCount, 8)
        assert.deepEqual(layout.uncaptionedEdges, ['result-delivery', 'submit-failed', 'run-failed', 'review-failed'])
        if (width === 480) assert.ok(layout.diagramWidth >= 345, 'single-column layout uses the extra width')
        if (layout.columns === 2) assert.ok(layout.diagramWidth > 300 && layout.diagramWidth <= 329, 'paired cards use more of the available width')
        assert.equal(layout.lineHeight, '1px')
        assert.ok(layout.gridInset <= 1, `${width}: flow card must align to the right grid edge`)
        assert.equal(layout.sharesHostRow, layout.columns === 2, `${width}: use the free fourth slot only on two-column layouts`)
        await assertFlowLights()
        assert.ok(layout.smallestLabel >= 11, `${width}: ${JSON.stringify(layout)}`)
        if (FLOW_SCREENSHOT_DIR && [1440, 390].includes(width)) await flow.screenshot({ path: join(FLOW_SCREENSHOT_DIR, `flow-${width}.png`) })
        console.log(`ok task flow ${width}px: ${Math.round(layout.height)}px high`)
      }
      assert.equal(await flow.getByRole('button', { name: '填充模拟数据' }).count(), 0)
      assert.equal(await page.locator('.worker-status').count(), 0)
      flowUnavailable = true
      await page.getByText('未取得生成任务快照，不能视为 0 单。', { exact: true }).waitFor()
      await flow.locator('svg:visible [data-node="running"]').getByText('—', { exact: true }).waitFor()
      assert.equal(await litEdges.count(), 0)
      flowUnavailable = false
      await page.locator('.queue-chart-slot .chart-stage').waitFor()
      await page.setViewportSize({ width: 1440, height: 900 })
      await sider.getByRole('menuitem', { name: '任务执行查看' }).click()
      await page.getByText('生成任务运营列表', { exact: true }).waitFor()
      assert.equal(await page.getByRole('checkbox', { name: '仅看待复核' }).count(), 0)
      assert.deepEqual(unexpected, [], 'unexpected fetches were not forwarded')
      assert.deepEqual(pageErrors, [])
      return
    }
    const views = domain === 'admin' ? adminViews : userViews
    for (const [index, [name, selector, text]] of views.entries()) {
      const mark = index ? (await motionLog(page)).length : 0
      try {
        if (index) await navigate(page, name)
        const section = page.locator('.pro-page-sections').locator(selector).filter(text ? { hasText: text } : {}).first()
        await section.waitFor({ state: 'visible' })
        await nextPaint(page)
        if (name === '积分明细') await assertWallet(page, calls, reduced)
        if (name === '可用模型目录') {
          await assertTargets(page, pageTargets[domain][name], reduced)
          await assertCatalogRefresh(page, catalogRefresh, reduced)
        }
        if (name === '邀请关系') await assertReferralEntrance(page, mark, reduced)
        if (name === 'Skill 工作台') await assertSkillEntrance(page, mark, reduced)
        if (!reduced) {
          await page.waitForFunction(({ ids, mark }) => window.browserMotion.filter(a => ids.includes(a.id)).length > mark, { ids: WAAPI, mark })
          const records = (await motionLog(page)).slice(mark)
          for (const record of records) {
            assert.equal(Number(record.frames[0].opacity), 0)
            assert.equal(Number(record.frames.at(-1).opacity), 1)
            const distance = record.id === 'workspace-content' ? 8 : 12
            assert.match(record.frames[0].translate, new RegExp(`^0(?:px)? ${distance}px$`), 'inner fly-in must travel less than the shell')
            assert.equal(record.frames.at(-1).translate, 'none', 'entrance must settle at natural layout position')
          }
          await finishVisibleMotion(page)
          if (name === '运营总览' && viewport.width > 900) await assertLivePolling(page, calls)
        } else {
          // Check paint and an actual scroll in case offscreen observers were installed.
          await section.evaluate(el => el.scrollIntoView({ block: 'center', behavior: 'instant' }))
          await nextPaint(page)
          assert.equal(await page.locator(`[${waitingAttr}]`).count(), 0, 'reduced motion must leave no content pending')
          assert.deepEqual((await motionLog(page)).slice(mark), [], 'reduced motion must not create workspace WAAPI effects')
        }
        if (name !== '可用模型目录') await assertTargets(page, pageTargets[domain][name] ?? [], reduced)
        await finishVisibleMotion(page)
        assert.deepEqual(unexpected, [], 'unexpected fetches were not forwarded')
        assert.deepEqual(pageErrors, [], 'workspace should mount without browser errors')
        console.log(`ok ${domain} ${viewport.width} ${reduced ? 'reduced' : 'normal'} ${name}`)
      } catch (error) {
        const motion = await motionLog(page)
        throw new Error(`${domain} ${viewport.width} ${reduced ? 'reduced' : 'normal'} ${name}\n${JSON.stringify({ unexpected, pageErrors, calls, currentMotion: motion.slice(mark) })}`, { cause: error })
      }
    }
    if (domain === 'user' && viewport.width < 900 && !reduced) await assertPreferenceChange(page)
  } finally {
    refreshResponse.resolve()
    await context.close()
  }
}

// A fresh dev instance on an ephemeral loopback port, independent of the Vite
// proxy configuration, dotenv files, existing servers, and personal browser profiles.
const cacheDir = await mkdtemp(join(tmpdir(), 'workspace-motion-vite-'))
let server, browser
try {
  server = await createServer({
    root, cacheDir, configFile: false, envFile: false, plugins: [vue()], logLevel: 'error',
    define: { 'import.meta.env.VITE_API_BASE_URL': JSON.stringify('') },
    server: { host: '127.0.0.1', port: 0, hmr: false, preTransformRequests: false },
  })
  await new Promise((resolve, reject) => {
    server.httpServer.once('error', reject)
    server.httpServer.listen({ port: 0, host: '127.0.0.1' }, resolve)
  })
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`
  browser = await chromium.launch({ executablePath: CHROME_BIN, headless: true })
  const cases = [
    ['desktop', { width: 1440, height: 1000 }, false],
    ['mobile', { width: 390, height: 844 }, false],
    ['reduced', { width: 390, height: 844 }, true],
  ]
  const runs = cases.flatMap(([label, viewport, reduced]) => ['user', 'admin'].map(domain => ({ domain, viewport, reduced, name: `${domain}-${label}` })))
    .filter(run => (!FLOW_LAYOUT_ONLY || run.domain === 'admin') && (!BROWSER_MOTION_CASE || run.name === BROWSER_MOTION_CASE))
  assert.ok(runs.length, `Unknown BROWSER_MOTION_CASE: ${BROWSER_MOTION_CASE}`)
  for (const { domain, viewport, reduced } of runs) await checkWorkspace(browser, origin, domain, viewport, reduced)
} finally {
  await browser?.close()
  await server?.close()
  await rm(cacheDir, { recursive: true, force: true })
}
