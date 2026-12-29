import assert from 'node:assert/strict'
import { existsSync, readFileSync } from 'node:fs'
import { test } from 'node:test'
import { createMockApi } from './fixtures/mock.ts'

const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')

test('both workspaces share the glass navigation insets and corner radius', () => {
  const layout = read('../src/layouts/WorkspaceLayout.vue')
  assert.match(layout, /class="pro-shell operator-glass"/)
  assert.match(layout, /<header class="pro-header pro-header-glass">\s*<svg class="pro-glass-filter"/)
  const styles = read('../src/styles/app.css')
  assert.match(styles, /\.operator-glass \.pro-sider \{\s*inset-block: var\(--operator-glass-gap\);[^}]*border-radius: var\(--operator-glass-radius\)/)
  assert.match(styles, /\.pro-header\.pro-header-glass::before \{[^}]*inset: var\(--operator-glass-gap\) var\(--operator-glass-side-gap\);[^}]*border-radius: var\(--operator-glass-radius\)/)
})

test('glass styling includes portalled overlays and preserves solid table backgrounds', () => {
  const entry = read('../src/main.ts')
  const glass = read('../src/styles/liquid-glass.css')
  assert.match(entry, /import '\.\/styles\/liquid-glass\.css'/)
  assert.match(entry, /document\.documentElement\.setAttribute\('data-workspace-glass'/)
  for (const surface of ['.ant-card', '.catalog-card', '.summary-card', '.ops-block', '.ant-modal-content', '.ant-drawer-content', '.ant-dropdown-menu', '.ant-popover-inner', '.ant-select-dropdown', '.ant-picker-panel-container', '.ant-tooltip-inner']) {
    assert.ok(glass.includes(surface), surface)
  }
  assert.match(glass, /\.ant-table\s*\{ background: var\(--pro-surface\)/)
  assert.match(glass, /prefers-reduced-transparency: reduce[\s\S]*backdrop-filter: none/)
  assert.match(glass, /:is\(\.pro-content, \.pro-auth-content, \.ant-modal, \.ant-drawer, \.ant-popover\) :is\(\s*\.ant-btn-default, \.ant-btn-dashed, \.ant-btn-primary/)
  assert.match(glass, /@media \(prefers-reduced-motion: no-preference\)[\s\S]*animation: glass-modal-zoom-in/)
  assert.match(glass, /@keyframes glass-modal-zoom-in \{ from \{ transform: scale\(\.86\); \} to \{ transform: none; \} \}/)
  assert.match(glass, /\.ant-modal\.ant-zoom-leave-active \{\s*animation: glass-modal-zoom-out 160ms/)
  assert.match(glass, /\.ant-modal-mask\.ant-fade-leave-active \{\s*animation: glass-modal-mask-out 160ms/)
  assert.match(glass, /@keyframes glass-modal-zoom-out \{[^\n]+opacity: 0;/)
  assert.doesNotMatch(glass, /\.ant-zoom-leave[^}]*visibility: hidden/)
  assert.match(glass, /\.ant-modal-content \{\s*-webkit-backdrop-filter: blur\(9px\);\s*backdrop-filter: blur\(9px\)/)
  assert.match(glass, /:is\(\.ant-dropdown, \.ant-select-dropdown, \.ant-picker-dropdown, \.ant-popover, \.ant-tooltip\):is\([^)]+\.ant-slide-up-enter[^)]+\) \{[^}]+opacity: 1;/)
  assert.match(glass, /@keyframes glass-popup-in \{ from \{ translate: 0 3px; \} to \{ translate: none; \} \}/)
  assert.match(glass, /\.ant-segmented-item-selected:not\(\.ant-segmented-item-disabled\), \.ant-segmented-thumb,\s*\.ant-radio-group > \.ant-radio-button-wrapper-checked[^\n]+\n\) \{\s*background: var\(--material-option-fill\);\s*box-shadow: var\(--material-option-shadow\)/)
})

test('login and overview keep default sizing while other workspace pages use small controls', () => {
  assert.doesNotMatch(read('../src/App.vue'), /component-size/)
  const layout = read('../src/layouts/WorkspaceLayout.vue')
  assert.match(layout, /<a-config-provider :component-size="!state\.profile \|\| state\.currentTab === '概览' \? undefined : 'small'"/)
  assert.doesNotMatch(read('../src/components/auth/AuthPanel.vue'), /\bsize="large"/)
  const referrals = read('../src/modules/admin-referrals/index.vue')
  assert.doesNotMatch(referrals, /\b(?:component-size|size)\s*=/)
  assert.doesNotMatch(referrals, /\.ant-table-cell[^{}]*\{[^}]*\bpadding(?:-[\w-]+)?\s*:/)
  assert.doesNotMatch(read('../src/modules/model-diagnostics/index.vue'), /\.model-table[^{}]*\{[^}]*\bpadding(?:-inline)?:/)
})

test('the workspace uses the configured service URL with no bundled mock API', () => {
  const workspace = read('../src/workspace/use-workspace.ts')
  const client = read('../src/api/client.ts')
  assert.match(workspace, /const api = new ApiClient\(domain, fetch, import\.meta\.env\.VITE_API_BASE_URL \|\| '', undefined, false, true\)/)
  assert.doesNotMatch(workspace, /createMockApi|VITE_API_MODE|VITE_BROWSER_FLOW/)
  assert.doesNotMatch(read('../src/layouts/WorkspaceLayout.vue'), /开发模拟数据|隔离验收/)
  assert.match(client, /\$\{this\.baseUrl\}\/api\/v1/)
  for (const filename of ['mock.ts', 'mock-activation-export.ts', 'mock-usage.ts']) {
    assert.equal(existsSync(new URL(`../src/api/${filename}`, import.meta.url)), false)
  }
})

test('both workspaces restore and maintain browser sessions without a manual renewal action', () => {
  const workspace = read('../src/workspace/use-workspace.ts')
  const account = read('../src/modules/account/index.vue')
  assert.match(workspace, /const restoringSession = ref\(true\)/)
  assert.match(workspace, /await api\.maintainBrowserSession\(\)/)
  assert.match(workspace, /visibilitychange/)
  assert.doesNotMatch(account, /续签会话|state\.refreshSession/)
})

test('user and admin page maps load their respective feature views', () => {
  const layout = read('../src/layouts/WorkspaceLayout.vue')
  assert.match(layout, /'概览': defineAsyncComponent\(\(\) => import\('\.\.\/modules\/overview\/index\.vue'\)\)/)
  assert.match(layout, /'积分钱包': defineAsyncComponent\(\(\) => import\('\.\.\/modules\/wallet\/index\.vue'\)\)/)
  assert.match(layout, /'用户管理': defineAsyncComponent\(\(\) => import\('\.\.\/modules\/users\/index\.vue'\)\)/)
  assert.match(layout, /'激活码': defineAsyncComponent\(\(\) => import\('\.\.\/modules\/admin-activations\/index\.vue'\)\)/)
  assert.match(layout, /title: '用户与权限', items: \[[^\]]*'激活码'/)
  assert.match(layout, /title: '创作与开发'/)
  assert.match(layout, /title: '钱包与积分'.*'购买积分', '我的充值记录'.*'积分钱包'/)
  assert.match(layout, /title: '财务与积分'.*'积分套餐'.*'充值记录'/)
})

test('the user workspace has no activation page, navigation entry, or membership display or request', () => {
  const layout = read('../src/layouts/WorkspaceLayout.vue')
  const userPages = layout.slice(layout.indexOf('const userPages'), layout.indexOf('const adminPages'))
  const userNavigation = layout.match(/title: '创作与开发'[\s\S]*?(?=function label)/)?.[0]
  assert.ok(userNavigation)
  assert.doesNotMatch(userPages + userNavigation, /激活码|activations/)
  assert.doesNotMatch(layout, /激活与会员/)
  assert.doesNotMatch(read('../src/modules/overview/index.vue'), /激活|会员|membership/i)
  const workspace = read('../src/workspace/use-workspace.ts')
  assert.match(workspace, /if \(tab !== '概览' && !tabs\.value\.includes\(tab\)\) return/)
  assert.doesNotMatch(workspace, /api\.(membership|redemptions|redeem)\(/)
})

test('only the user and operator HTML entries remain, with no API Key playground link', () => {
  const config = read('../vite.config.ts')
  assert.match(config, /user:.*\.\/index\.html/)
  assert.match(config, /admin:.*\.\/admin\/index\.html/)
  assert.match(read('../index.html'), /id="app" data-workspace="user"/)
  assert.match(read('../admin/index.html'), /id="app" data-workspace="admin"/)
  assert.match(read('../src/main.ts'), /root\?\.dataset\.workspace/)
  assert.doesNotMatch(read('../src/main.ts'), /location\.pathname/)
  for (const path of ['../vite.config.ts', '../src/layouts/WorkspaceLayout.vue', '../src/modules/api-keys/index.vue']) {
    assert.doesNotMatch(read(path), /api-playground|API Key 测试台/)
  }
  assert.equal(existsSync(new URL('../api-playground/index.html', import.meta.url)), false)
})

test('neither workspace exposes an operation log page or menu item', () => {
  const layout = read('../src/layouts/WorkspaceLayout.vue')
  assert.doesNotMatch(layout, /操作记录|modules\/operations/)
  assert.equal(existsSync(new URL('../src/modules/operations/index.vue', import.meta.url)), false)
  assert.doesNotMatch(layout, /服务器错误日志|modules\/server-errors/)
  assert.equal('adminOperationLogs' in createMockApi('admin'), false)
})

test('UTC+8 date pickers emit wall-clock string values for API filters', () => {
  for (const page of ['wallet', 'api-keys', 'admin-referrals', 'recharges', 'admin-generations']) {
    const view = read(`../src/modules/${page}/index.vue`)
    assert.doesNotMatch(view, /<a-date-picker\b/)
    const pickers = view.match(/<BusinessDatePicker\b[^>]+>/g) || []
    assert.ok(pickers.length > 0, `${page} has a picker`)
    for (const picker of pickers) assert.match(picker, /value-format="YYYY-MM-DDTHH:mm:ss"/)
  }
})

test('the operator homepage owns the read-only flow while the task list keeps status filters', () => {
  const view = read('../src/modules/admin-generations/index.vue')
  assert.doesNotMatch(view, /<StatusCards|generationStatusOptions|<EChart|adminOverview\(|近 7 天任务趋势/)
  assert.match(view, /<a-table-column key="status"[^>]*><template[^>]*>[\s\S]*?<a-tag[^>]*>\{\{ taskDeliveryProgressLabel\(record\) \}\}<\/a-tag>[\s\S]*?<a-tooltip v-if="failureReason\(record\)"[\s\S]*?<\/a-tooltip>\s*<div[^>]*>\{\{ reviewReason\(record\) \}\}<\/div>\s*<\/template>/)
  assert.match(view, /<a-table-column key="settlement_status"[^>]*><template[^>]*>\{\{ adminBillingLabel\(record\) \}\}/)
  assert.match(view, /liveTask\.status_reason === 'response_incomplete'[^>]*>\s*<dt>状态原因<\/dt><dd>响应不完整/)
  assert.doesNotMatch(view, /GenerationFlow/)
  const overview = read('../src/modules/admin-overview/index.vue')
  assert.match(overview, /<div class="live-grid">[\s\S]*?id="ops-queue"[\s\S]*?id="ops-pressure"[\s\S]*?id="ops-host"[\s\S]*?<\/section>\s*<GenerationFlow class="live-flow" :queue="queue" :stale="queueStale" \/>\s*<\/div>/)
  assert.match(overview, /\.live-flow \{ grid-column: 1 \/ -1; align-self: stretch; display: flex; flex-direction: column; \}/)
  assert.match(overview, /\.live-flow :deep\(\.flow-rail\) \{ flex: 1 0 auto; display: grid; align-content: center; \}/)
  assert.match(overview, /\.live-section \{ container: overview-live \/ inline-size;/)
  assert.match(overview, /@container overview-live \(min-width: 640px\) \{\s*\.live-grid \{ grid-template-columns: repeat\(2, minmax\(0, 1fr\)\);/)
  assert.match(overview, /@container overview-live \(min-width: 940px\) \{\s*\.live-grid \{ grid-template-columns: minmax\(0, 1\.1fr\) repeat\(2, minmax\(0, 1fr\)\);/)
  assert.match(view, /<a-card title="生成任务运营列表"[\s\S]*?<a-form[^>]+@submit\.prevent="submitFilters"[\s\S]*?<\/a-form>[\s\S]*?<a-table class="task-table"/)
  assert.doesNotMatch(view, /filterTarget|filterShortcut|task-header-filters/)
  assert.doesNotMatch(read('../src/layouts/WorkspaceLayout.vue'), /taskFilterTarget/)
  for (const [label, field] of [['用户名', 'username'], ['模型 ID', 'model_id'], ['配置 UUID', 'offering_id']]) {
    assert.ok(view.includes(`label="${label}"><a-input v-model:value="state.adminGenerationFilters.${field}" placeholder="精确匹配"`))
  }
  const flow = read('../src/modules/admin-generations/GenerationFlow.vue')
  for (const step of ['start', 'submitting', 'running', 'evidence', 'delivered', 'submit_unknown', 'failed', 'settling', 'settled']) {
    assert.match(flow, new RegExp(`id: '${step}', label:`))
  }
  assert.match(flow, /id: 'async-handoff', from: 'evidence', to: 'settling'/)
  assert.doesNotMatch(flow, /(?:from|to): 'billing_worker'/)
  assert.match(flow, /class="flow-rail"[^>]* role="region"/)
  assert.doesNotMatch(flow, /overflow-x:\s*auto|min-width:\s*1000px|emit\('select'/)
  assert.match(flow, /@container task-flow \(width < \d+px\)/)
  assert.doesNotMatch(flow, /animation: branch-sweep|flowCounts|failureIncrease/)
  assert.match(view, /v-model:value="state\.adminGenerationFilters\.status"/)
  const options = read('../src/modules/generations/status.ts')
  const cards = read('../src/modules/generations/StatusCards.vue')
  assert.match(options, /settlement_pending: '待结算'/)
  assert.match(cards, /:aria-pressed="status === option\.value"/)
  assert.match(cards, /formatBusinessNumber\(statusCount\(option\.value\)\)/)
})

test('share relationship tables retain column headers and use text-only empty rows', () => {
  const view = read('../src/modules/invites/index.vue')
  for (const [source, empty] of [['inviteCodes', '暂无邀请码'], ['referrals', '暂无直属下游']]) {
    const table = view.split(`:data-source="state.${source}"`)[1].split('</a-table>')[0]
    assert.match(table, new RegExp(`<template #emptyText>[^\n]*正在读取…[^\n]*${empty}`))
    assert.match(table, /<a-table-column/)
  }
  assert.doesNotMatch(view, /<a-empty|<a-table v-if=/)
})

test('invite history fits its card without a horizontal scroll requirement or size overrides', () => {
  const view = read('../src/modules/invites/index.vue')
  const table = view.split(':data-source="state.inviteCodes"')[1].split('</a-table>')[0]
  assert.doesNotMatch(table, /:scroll=|\bsize\s*=/)
  assert.equal((table.match(/<a-table-column\b/g) ?? []).length, 3)
  assert.match(table, /record\.note\?\.trim\(\)/)
  assert.match(table, /<time[^>]+:datetime="record\.created_at"/)
  assert.match(table, /inviteStatus\(record\.status\)/)
  assert.match(view, /status === 'active'\) return '可用'/)
  assert.match(view, /status === 'disabled'\) return '已停用'/)
})

test('task lists preserve column widths and move operator billing detail out of rows', () => {
  const admin = read('../src/modules/admin-generations/index.vue')
  const table = admin.slice(admin.indexOf('<a-table '), admin.indexOf('</a-table>'))
  assert.match(table, /table-layout="fixed"[^>]+:scroll=/)
  assert.match(table, /class="cell-ellipsis" :title="record\.model \|\| record\.model_id"/)
  assert.doesNotMatch(table, /upstream_consume_raw|reserved_points|data-index="id"/)
  const drawer = admin.slice(admin.indexOf('<a-drawer title="任务详情"'), admin.indexOf('</a-drawer>'))
  assert.match(drawer, /inspectedTask\.upstream_consume_raw/)
  assert.doesNotMatch(drawer, /退还积分/)
  assert.match(table, /title="上游净成本（元）"[^>]*>[\s\S]*:title="upstreamNetCost\(record\)"/)
  assert.match(admin, /上游原始退款（元）<\/dt><dd>\{\{ state\.formatPoints\(inspectedTask\.upstream_refund_raw\) \}\}/)
  assert.doesNotMatch(admin.slice(admin.indexOf('<template>')), /USD|美元/)
  assert.match(admin, /text-overflow: ellipsis; white-space: nowrap/)
  const user = read('../src/modules/user-generations/index.vue')
  assert.match(user, /class="user-task-table" table-layout="fixed"/)
  assert.match(user, /class="task-cell-ellipsis" :title="state\.publicText\(record\.model/)
})

test('test fixture writes remain visible through scoped reads', async () => {
  const creator = createMockApi('user')
  const creatorLogin = await creator.login('creator', 'demo password')
  creator.setToken(creatorLogin.access_token, creatorLogin.refresh_token)
  const invite = await creator.createInviteCode('验收')
  const key = await creator.createKey('验收', [], '1', null)
  assert.match(invite.secret, /^[A-Z0-9]{6}$/)
  assert.match(key.secret, /^sk-[A-Za-z0-9_-]{43}$/)
  const storedInvite = (await creator.inviteCodes()).items.find(item => item.id === invite.id)
  const storedKey = (await creator.keys()).items.find(item => item.key_id === key.key_id)
  assert.equal(storedInvite.note, '验收')
  assert.equal(storedInvite.prefix, '******')
  assert.equal(storedKey.alias, '验收')
  assert.equal('secret' in storedInvite, false)
  assert.equal('secret' in storedKey, false)
  const api = createMockApi('admin')
  const originalKey = (await api.keys()).items[0]
  await api.keyStatus(originalKey.key_id, 'pause')
  assert.equal((await api.keys()).items[0].status, 'paused')
  const history = await api.keyJobs(originalKey.key_id)
  const usage = await api.keyUsage(originalKey.key_id)
  await api.deleteKey(originalKey.key_id)
  assert.equal((await api.keys()).items[0].status, 'revoked')
  await assert.rejects(api.keyStatus(originalKey.key_id, 'resume'), { status: 404 })
  assert.deepEqual(await api.keyJobs(originalKey.key_id), history)
  assert.deepEqual(await api.keyUsage(originalKey.key_id), usage)
  const user = (await api.adminUsers()).items[0]
  const before = (await api.wallet()).available_points
  const added = await api.rechargeUser(user.id, user.username, '0.000001', '验收', 'test-recharge-1')
  assert.equal(added.replayed, false)
  assert.equal((await api.rechargeUser(user.id, user.username, '0.000001', '验收', 'test-recharge-1')).replayed, true)
  assert.equal((await api.adminRecharges({ source: 'manual_recharge' })).items[0].id, added.id)
  const userHistory = await api.adminRecharges({ username: user.username.toUpperCase() })
  assert.equal(userHistory.items[0].id, added.id)
  assert.equal(userHistory.items[0].reason, '验收')
  assert.ok(userHistory.items.every(item => item.user_id === user.id))
  assert.deepEqual((await api.adminRecharges({ username: user.username.slice(1) })).items, [])
  assert.notEqual((await api.wallet()).available_points, before)
  const reversed = await api.reverseRecharge(added.id, '撤销验收', 'test-reverse-1')
  assert.equal(reversed.Replayed, false)
  assert.equal((await api.reverseRecharge(added.id, '撤销验收', 'test-reverse-1')).Replayed, true)
  assert.ok((await api.adminRecharges()).items[0].reversal)

  const listedJobs = await api.adminGenerations({ status: 'failed' })
  assert.deepEqual(listedJobs.items, [])
  assert.deepEqual(listedJobs.status_counts, { succeeded: 1, submit_unknown: 1 })
  const [task] = (await api.adminGenerations({ status: 'succeeded' })).items
  assert.equal(task.model_id, 'demo-image')
  assert.deepEqual((await api.adminGenerations({ model_id: 'demo-image', status: 'failed' })).status_counts, { succeeded: 1 })
  for (const model_id of ['DEMO-image', 'demo', task.model]) {
    const mismatched = await api.adminGenerations({ model_id })
    assert.deepEqual(mismatched.items, [])
    assert.deepEqual(mismatched.status_counts, {})
  }
  assert.equal(task.refundable, true)
  await assert.rejects(api.refundGeneration(task.id, '测试退还'), { status: 401 })
  const login = await api.login('operator', 'demo password')
  api.setToken(login.access_token, login.refresh_token)
  const walletBefore = await api.wallet()
  assert.equal((await api.refundGeneration(task.id, '测试退还')).refund_amount, '1.000000')
  assert.equal((await api.refundGeneration(task.id, '测试退还')).replayed, true)
  const updated = (await api.adminGenerations()).items[0]
  assert.equal(updated.refundable, false)
  assert.equal(updated.refunded_points, task.actual_charged_points)
  assert.equal((await api.wallet()).version, walletBefore.version + 1)
  assert.equal((await api.consumption()).items[0].refunded_points, task.actual_charged_points)

  const { items: offerings } = await api.upstreamOfferings()
  const token = offerings.find(item => item.model_id === 'demo-text')
  assert.equal(token.available, false)
  await api.startOperatorModelTest({ model_id: token.model_id, mode: 'text_chat', template_version: 1, parameters: { prompt: 'Text test' } }, {}, 'token-pass')
  await api.setUpstreamOfferingEnabled(token.offering_id, true)
  assert.equal((await api.publicModels()).items.find(item => item.id === token.public_model_id).price.unit, 'token')
  assert.equal((await api.models()).items.some(item => item.id === token.public_model_id), true)
  await assert.rejects(api.quoteParameters(token.public_model_id))

  const offering = offerings.find(item => item.model_id === 'demo-image')
  const initial = await api.modelPreflight(offering.offering_id)
  assert.deepEqual(initial.missing, ['publication_state'])
  assert.equal('latest_decision' in initial, false)
  assert.equal('reviewed_at' in initial, false)
  const { offering_id, public_model_id, source_snapshot_id } = offering
  const imageTest = { model_id: public_model_id, mode: 'image_generation', template_version: 1, parameters: { prompt: 'Image test' } }
  await api.startOperatorModelTest(imageTest, {}, 'initial-image-pass')
  await api.setUpstreamOfferingEnabled(offering_id, true)
  const listed = (await api.upstreamOfferings()).items.find(item => item.offering_id === offering_id)
  assert.equal(listed.status, 'published')
  assert.equal(listed.available, true)
  assert.equal((await api.publicModels()).items.some(item => item.id === public_model_id), true)
  assert.equal((await api.models()).items.some(item => item.id === public_model_id), true)
  assert.deepEqual(await api.quoteParameters(public_model_id), { parameters: {} })
  await api.setUpstreamOfferingEnabled(offering_id, false)

  const conversion = { quota_per_usd: 500000, evidence_reference: 'AICost 用量记录' }
  const draft = await api.saveUpstreamPriceDraft(public_model_id, {
    snapshot_id: source_snapshot_id, model_id: offering.model_id, expected_version: offering.version,
    aicost_billing: { ...conversion, channel_markups: { standard: '0', backup: '12.5' } },
  })
  assert.equal(draft.upstream_reference.group, 'standard')
  assert.equal(draft.upstream_reference.price_multiplier, '1')
  assert.deepEqual(draft.pricing_rule, { unit: 'request', per_request: '0.400000' })
  const saved = (await api.upstreamOfferings()).items.find(item => item.offering_id === offering_id)
  assert.equal(saved.group, 'standard')
  assert.deepEqual(saved.aicost_billing.channel_markups, { standard: '0', backup: '12.5' })
  const cleared = await api.saveUpstreamPriceDraft(public_model_id, {
    snapshot_id: source_snapshot_id, model_id: offering.model_id, expected_version: saved.version,
    aicost_billing: { ...conversion, channel_markups: {} },
  })
  assert.equal(cleared.upstream_reference.price_multiplier, '1.5')
  assert.deepEqual(cleared.pricing_rule, { unit: 'request', per_request: '0.600000' })
  assert.equal(cleared.aicost_billing.channel_markups, undefined)
  assert.equal(saved.fixed_group, undefined)
  assert.equal(saved.execution_group, undefined)
  const parameters = { size: { values: ['1024x1024'] } }
  const evidence = await api.importModelTest(offering_id, {
    source_snapshot_id, tested_at: '2026-12-15T00:00:00Z', upstream_request_id: 'image-request-1',
    source_reference: conversion.evidence_reference, evidence_summary: '用量与图像结果已核对', parameters_summary: { count: 4, size: '1024x1024' },
    usage_reconciled: true, result_verified: true,
    capability: {
      endpoint_type: 'image_generation', request_schema: {}, response_schema: {}, contract_passed: true,
      constraints_json: {
        quote_contract: { fixed_maximum: 1, platform_maximum: 1, parameters },
        aicost_billing: { group: 'backup', quota_per_usd: conversion.quota_per_usd },
      },
      reviewed_public_parameters: parameters,
    },
  })
  const reviewed = (await api.upstreamOfferings()).items.find(item => item.offering_id === offering_id)
  assert.equal(reviewed.group, 'standard')
  assert.equal(reviewed.execution_group, undefined)
  const candidates = await api.modelPreflight(offering_id)
  assert.ok(candidates.price_version_id)
  assert.deepEqual(candidates.capability_ids, [evidence.capability_id])
  assert.deepEqual(candidates.test_ids, [evidence.test_id])
  assert.equal(reviewed.connectivity_status, 'untested')
  await api.setUpstreamOfferingEnabled(offering_id, true)
  await assert.rejects(api.saveUpstreamPriceDraft(public_model_id, {
    snapshot_id: source_snapshot_id, model_id: offering.model_id, expected_version: cleared.version, markup_percent: '20',
  }), /报价版本冲突/)
  const publicModel = (await api.publicModels()).items.find(item => item.id === public_model_id)
  assert.equal(publicModel.price.max_points, '0.600000')
  assert.ok((await api.models()).items.some(item => item.id === public_model_id))
  assert.deepEqual(await api.quoteParameters(public_model_id), { parameters: {} })
  const quote = await api.createQuote({ model_id: public_model_id, parameters: {} })
  assert.equal(quote.quoted_points, '0.600000')
  assert.equal(quote.max_points, '0.600000')
  assert.deepEqual((await api.modelPreflight(offering_id)).missing, [])
  await api.importModelTest(offering_id, {
    source_snapshot_id, tested_at: '2026-12-16T00:00:00Z', upstream_request_id: 'image-request-2',
    source_reference: '复测记录', evidence_summary: '再次核对用量与图像结果', parameters_summary: { count: 4, size: '1024x1024' },
    usage_reconciled: true, result_verified: true, capability_id: evidence.capability_id,
  })
  assert.deepEqual((await api.modelPreflight(offering_id)).missing, [])
  assert.equal((await api.upstreamOfferings()).items.find(item => item.offering_id === offering_id).available, true)
  assert.deepEqual(await api.quoteParameters(public_model_id), { parameters: {} })
  await api.setUpstreamOfferingEnabled(offering_id, false)
  assert.equal((await api.publicModels()).items.some(item => item.id === public_model_id), false)
  await assert.rejects(api.quoteParameters(public_model_id))

  assert.deepEqual(await api.upstreamMarkup(), { markup_percent: '50', price_multiplier: '1.5' })
  const setting = { markup_percent: '12.5', price_multiplier: '1.125' }
  assert.deepEqual(await api.saveUpstreamMarkup('12.500'), setting)
  assert.deepEqual(await api.upstreamMarkup(), setting)
  assert.equal((await api.upstreamModelCatalog(source_snapshot_id)).default_markup_percent, '12.5')
  const pinned = (await api.upstreamOfferings()).items.find(item => item.offering_id === offering_id)
  assert.equal(pinned.price_multiplier, '1.5')
  const inherited = await api.saveUpstreamPriceDraft(public_model_id, {
    snapshot_id: source_snapshot_id, model_id: offering.model_id, expected_version: pinned.version, capability: offering.capability,
  })
  assert.equal(inherited.upstream_reference.price_multiplier, '1.125')
  assert.equal(inherited.upstream_reference.aicost_billing.markup_percent, '12.5')
  assert.equal(inherited.upstream_reference.aicost_billing.points_per_usd, undefined)
  assert.deepEqual(inherited.pricing_rule, { unit: 'request', per_request: '0.450000' })
})

test('activation paging uses opaque cursors', () => {
  const workspace = read('../src/workspace/use-workspace.ts')
  const client = read('../src/api/client.ts')
  assert.match(client, /redemptions\(cursor = ''\).*cursor=/)
  assert.match(client, /operatorCodes\(cursor = ''\).*cursor=/)
  assert.match(workspace, /api\.operatorCodes\(cursor\)/)
})
