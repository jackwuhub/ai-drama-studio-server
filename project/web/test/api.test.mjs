import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync } from 'node:fs'
import { ApiClient, ApiError, formatActualCharge, formatPoints, refundablePoints, validAccount, validExistingAccount, validPassword, validPoints } from '../src/api/client.ts'

function mockClient(domain, replies, storage, baseUrl = '') {
  const calls = []
  const client = new ApiClient(domain, async (url, init) => {
    calls.push({ url, ...init })
    const reply = replies.shift()
    assert.ok(reply, `unexpected request ${url}`)
    return new Response(reply.body === undefined ? null : JSON.stringify(reply.body), {
      status: reply.status ?? 200,
      headers: { 'Content-Type': 'application/json' },
    })
  }, baseUrl, storage)
  return { client, calls }
}

// Opaque v2-shaped, domain-scoped generation cursors; clients must not decode or rewrite them.
const userGenerationCursor = 'djJ8dXNlcnxNTmtBOTJYUDJ5a3JIM3ByZTUyQjFBfDIwMjYtMTItMTVUMDA6MDA6MDBafDAwMDAwMDAwLTAwMDAtMDAwMC0wMDAwLTAwMDAwMDAwMDAwMQ'
const adminGenerationCursor = 'djJ8YWRtaW58N2ROZHhaUXo4RDFKNUVFYm5YVFFCZ3wyMDI2LTEyLTE1VDAwOjAwOjAwWnwwMDAwMDAwMC0wMDAwLTAwMDAtMDAwMC0wMDAwMDAwMDAwMDE'

test('user registration binds invitation only during creation and never sends a bearer token', async () => {
  const { client, calls } = mockClient('user', [{ status: 201, body: { user: { id: '1' } } }])
  await client.register('alice', 'this is a password', 'invite-123')
  assert.equal(calls[0].url, '/api/v1/auth/register')
  assert.deepEqual(JSON.parse(calls[0].body), { account: 'alice', password: 'this is a password', invite_code: 'invite-123' })
  assert.equal(calls[0].headers.Authorization, undefined)
  assert.ok(calls[0].headers['Idempotency-Key'])
})

test('user and operator calls use different paths and bearer credentials', async () => {
  const user = mockClient('user', [{ body: { access_token: 'u', refresh_token: 'ru' } }, { body: { account: 'alice' } }])
  const operator = mockClient('admin', [{ body: { access_token: 'a', refresh_token: 'ra' } }, { body: { account: 'operator' } }, { status: 201, body: { account: 'second' } }])
  user.client.setToken((await user.client.login('alice', 'password here')).access_token)
  operator.client.setToken((await operator.client.login('operator', 'password here')).access_token)
  await user.client.me()
  await operator.client.me()
  await operator.client.rename('second')
  assert.deepEqual(user.calls.map(c => c.url), ['/api/v1/auth/login', '/api/v1/me'])
  assert.deepEqual(operator.calls.map(c => c.url), ['/api/v1/admin/auth/login', '/api/v1/admin/me', '/api/v1/admin/me'])
  assert.equal(user.calls[1].headers.Authorization, 'Bearer u')
  assert.equal(operator.calls[1].headers.Authorization, 'Bearer a')
  assert.equal(user.calls[0].headers.Authorization, undefined)
  assert.equal(operator.calls[2].method, 'PATCH')
  assert.deepEqual(JSON.parse(operator.calls[2].body), { account: 'second' })
})

test('neither workspace client exposes an operation log reader', () => {
  for (const domain of ['user', 'admin']) {
    const { client } = mockClient(domain, [])
    assert.equal('adminOperationLogs' in client, false)
  }
})

test('AICost candidates are read only, uncached, and operator scoped', async () => {
  const report = { candidates: [{ model_id: 'unknown-model', kind: 'unknown' }], source_scope: 'channel:aicost', publishable: false }
  const { client, calls } = mockClient('admin', [{ body: report }])
  client.setToken('operator-session')
  assert.deepEqual(await client.aicostCandidates(), report)
  assert.equal(calls[0].url, '/api/v1/admin/upstream/channels/aicost/candidates')
  assert.equal(calls[0].method, 'GET')
  assert.equal(calls[0].cache, 'no-store')
  assert.equal(calls[0].body, undefined)
  assert.equal(calls[0].headers.Authorization, 'Bearer operator-session')
  await assert.rejects(mockClient('user', []).client.aicostCandidates(), { status: 404 })
})

test('draft probe plans and receipt reads are non-mutating; the operator-only POST confirms a fixed version with its supplied key', async () => {
  const receipt = { status: 'verified', test_id: 'test-1', request_id: 'request-1' }
  const plan = { enabled: true, offering_id: 'offer/one', price_version_id: 'price-1', snapshot_id: 'snapshot-1', model_id: 'gpt-image-2', estimated_usd: '0.4', group: 'standard', prompt: 'A red cube.' }
  const { client, calls } = mockClient('admin', [{ body: plan }, { body: receipt }, { body: receipt }, { body: receipt }])
  client.setToken('operator-session')
  assert.deepEqual(await client.draftModelProbePlan(plan.offering_id), plan)
  assert.deepEqual(await client.runDraftModelProbe(plan.offering_id, plan.price_version_id, 'a/b'), receipt)
  assert.deepEqual(await client.draftModelProbeReceipt(plan.offering_id, 'a/b'), receipt)
  assert.deepEqual(await client.runDraftModelProbe(plan.offering_id, plan.price_version_id, 'a/b'), receipt)
  const url = '/api/v1/admin/model-reviews/offerings/offer%2Fone/draft-probe'
  assert.deepEqual(calls.map(call => [call.method, call.url]), [['GET', url], ['POST', url], ['GET', `${url}?attempt_key=a%2Fb`], ['POST', url]])
  for (const call of calls) {
    assert.equal(call.headers.Authorization, 'Bearer operator-session')
    assert.equal(call.headers['X-Validation-User-Session'], undefined)
    assert.equal(call.headers['Idempotency-Key'], call.method === 'POST' ? 'a/b' : undefined)
    if (call.method === 'POST') assert.deepEqual(JSON.parse(call.body), { price_version_id: 'price-1', confirm: true })
    else assert.equal(call.body, undefined)
  }
})

test('reload restores each domain independently and 401 or logout removes its stored session', async () => {
  const entries = new Map()
  const storage = {
    getItem: key => entries.get(key) ?? null,
    setItem: (key, value) => entries.set(key, value),
    removeItem: key => entries.delete(key),
  }
  mockClient('user', [], storage).client.setToken('user-access', 'user-refresh')
  mockClient('admin', [], storage).client.setToken('old-admin-access', 'old-admin-refresh')
  assert.equal(mockClient('user', [], storage, 'https://other.example').client.hasSession(), false)

  const user = mockClient('user', [{ body: { account: 'alice' } }, { status: 401 }], storage)
  assert.equal((await user.client.me()).account, 'alice')
  assert.equal(user.calls[0].headers.Authorization, 'Bearer user-access')
  await assert.rejects(user.client.me(), error => error instanceof ApiError && error.status === 401)
  assert.equal(mockClient('user', [], storage).client.hasSession(), false)

  const admin = mockClient('admin', [{ body: { access_token: 'admin-access', refresh_token: 'admin-refresh' } }], storage)
  await admin.client.refreshSession()
  const reloaded = mockClient('admin', [{ status: 503 }], storage)
  assert.equal(await reloaded.client.logout(), false)
  assert.equal(reloaded.calls[0].headers.Authorization, 'Bearer admin-access')
  assert.deepEqual(JSON.parse(reloaded.calls[0].body), { refresh_token: 'admin-refresh' })
  assert.equal(mockClient('admin', [], storage).client.hasSession(), false)
})

test('points display uses the shared business number thresholds', () => {
  assert.equal(formatPoints('10'), '10')
  assert.equal(formatPoints('10.000000'), '10')
  assert.equal(formatPoints('0.000100'), '0.0001')
  assert.equal(formatPoints('0.000001'), '0.000001')
  assert.equal(formatPoints('-12345678901234567890.123450'), '-1234567890123456.79万')
  assert.equal(formatPoints(undefined), '—')
})

test('both domains revoke their server refresh session on logout', async () => {
  for (const [domain, path] of [['user', '/api/v1/auth/logout'], ['admin', '/api/v1/admin/auth/logout']]) {
    const { client, calls } = mockClient(domain, [{ status: 204 }])
    client.setToken('access-token', 'refresh-token')
    assert.equal(await client.logout(), true)
    assert.equal(calls.length, 1)
    assert.equal(calls[0].url, path)
    assert.equal(calls[0].headers.Authorization, 'Bearer access-token')
    assert.deepEqual(JSON.parse(calls[0].body), { refresh_token: 'refresh-token' })
    await assert.rejects(client.me(), /请先登录/)
  }
})

test('explicit refresh rotates both domain sessions once without replay', async () => {
  for (const [domain, path] of [['user', '/api/v1/auth/refresh'], ['admin', '/api/v1/admin/auth/refresh']]) {
    const { client, calls } = mockClient(domain, [{ body: { access_token: 'next-access', refresh_token: 'next-refresh' } }, { body: { account: 'owner' } }])
    client.setToken('old-access', 'old-refresh')
    const result = await client.refreshSession()
    assert.equal(result.refresh_token, 'next-refresh')
    assert.equal((await client.me()).account, 'owner')
    assert.equal(calls[0].url, path)
    assert.equal(calls[0].headers.Authorization, undefined)
    assert.deepEqual(JSON.parse(calls[0].body), { refresh_token: 'old-refresh' })
    assert.equal(calls[1].headers.Authorization, 'Bearer next-access')
  }
})

test('concurrent operations renew nearly expired access once before dispatch', async () => {
  const { client, calls } = mockClient('admin', [
    { body: { access_token: 'next-access', refresh_token: 'next-refresh', expires_in: 900 } },
    { body: { account: 'owner' } },
    { status: 201, body: { account: 'second' } },
  ])
  client.setToken('old-access', 'old-refresh', 1)
  await Promise.all([client.me(), client.rename('second')])
  assert.deepEqual(calls.map(call => call.url), ['/api/v1/admin/auth/refresh', '/api/v1/admin/me', '/api/v1/admin/me'])
  assert.equal(calls[0].headers.Authorization, undefined)
  assert.equal(calls[1].headers.Authorization, 'Bearer next-access')
  assert.equal(calls[2].headers.Authorization, 'Bearer next-access')
})

test('unknown or incomplete refresh clears memory and never retries', async () => {
  const unknown = new ApiClient('user', async () => { throw new Error('lost response') })
  unknown.setToken('old-access', 'old-refresh')
  await assert.rejects(unknown.refreshSession(), error => error instanceof ApiError && error.status === 0)
  await assert.rejects(unknown.me(), /请先登录/)
  const { client, calls } = mockClient('admin', [{ body: { access_token: 'next-access' } }])
  client.setToken('old-access', 'old-refresh')
  await assert.rejects(client.refreshSession(), /会话续签响应不完整/)
  await assert.rejects(client.me(), /请先登录/)
  assert.equal(calls.length, 1)
})

test('failed server logout reports unknown revocation and drops local credentials', async () => {
  const { client, calls } = mockClient('admin', [{ status: 503, body: { error: { code: 'INTERNAL_ERROR', message: '服务暂时不可用' } } }])
  client.setToken('access-token', 'refresh-token')
  assert.equal(await client.logout(), false)
  await assert.rejects(client.me(), /请先登录/)
  assert.equal(calls.length, 1)
})

test('401 clears session while preserving safe API error and request id', async () => {
  const { client, calls } = mockClient('user', [
    { status: 401, body: { error: { code: 'SESSION_EXPIRED', message: '已过期', request_id: 'req_1' } } },
  ])
  client.setToken('expired')
  await assert.rejects(client.me(), error => error instanceof ApiError && error.code === 'SESSION_EXPIRED' && error.requestId === 'req_1')
  await assert.rejects(client.me(), /请先登录/)
  assert.equal(calls.length, 1)
})

test('change password preserves whitespace and password validation rejects invalid input', async () => {
  const { client, calls } = mockClient('user', [{ status: 204 }])
  client.setToken('token')
  await client.changePassword('  old password  ', '  new password  ')
  assert.equal(JSON.parse(calls[0].body).new_password, '  new password  ')
  assert.ok(validPassword('  new password  '))
  assert.ok(validPassword('密码1234'))
  assert.ok(validPassword('😀'.repeat(16)))
  assert.ok(!validPassword('😀'.repeat(17)))
  assert.ok(!validPassword('short'))
  assert.ok(!validPassword('twelve\nletters'))
})

test('new account names are 6–16 ASCII characters; existing short names can still sign in', () => {
  assert.ok(validAccount('Alice_123'))
  assert.ok(validAccount('A_bc12'))
  assert.ok(validAccount('a'.repeat(16)))
  assert.ok(!validAccount('A_12'))
  assert.ok(!validAccount('A_123'))
  assert.ok(!validAccount('a'.repeat(17)))
  assert.ok(!validAccount('abcdef\n'))
  assert.ok(!validAccount('<script>'))
  assert.ok(validExistingAccount('A_12'))
  assert.ok(validExistingAccount('A_123'))
  assert.ok(validExistingAccount('a'.repeat(16)))
  assert.ok(!validExistingAccount('abc'))
  assert.ok(!validExistingAccount('a'.repeat(17)))
  assert.ok(!validExistingAccount('abcdef\n'))
})

test('network failures do not leak internal fetch errors', async () => {
  const client = new ApiClient('admin', async () => { throw new Error('sensitive URL') })
  await assert.rejects(client.login('admin', 'password'), error => error instanceof ApiError && error.status === 0 && !error.message.includes('sensitive'))
})

test('business paths and exact request body agree with registered Go routes', async () => {
  const { client, calls } = mockClient('user', Array.from({ length: 9 }, () => ({ body: { items: [] } })))
  client.setToken('user-session')
  await client.inviteCodes('cursor+/=')
  await client.referrals()
  await client.wallet()
  await client.membership()
  await client.redemptions()
  await client.redeem('secret-code')
  await client.keys()
  await client.models()
  await client.createKey('work', ['model-uuid'], '1.000001', null)
  assert.deepEqual(calls.map(call => call.url), [
    '/api/v1/invite-codes?limit=20&cursor=cursor%2B%2F%3D', '/api/v1/referrals?limit=20',
    '/api/v1/wallet', '/api/v1/me/activation', '/api/v1/me/activation-codes?limit=20',
    '/api/v1/activation-codes/redeem', '/api/v1/api-keys', '/api/v1/models', '/api/v1/api-keys',
  ])
  assert.deepEqual(JSON.parse(calls[5].body), { code: 'secret-code' })
  assert.deepEqual(JSON.parse(calls[8].body), { alias: 'work', allowed_offering_ids: ['model-uuid'], points_limit: '1.000001', expiration_mode: 'permanent' })
  assert.equal(calls[8].headers.Authorization, 'Bearer user-session')
})

test('Key creation defaults to all models and omits the points cap', async () => {
  const { client, calls } = mockClient('user', [{ body: { points_limit: null, model_access_mode: 'all' } }])
  client.setToken('user-session')
  const key = await client.createKey('unlimited')
  assert.deepEqual(JSON.parse(calls[0].body), { alias: 'unlimited', allowed_offering_ids: [], expiration_mode: 'permanent' })
  assert.equal(key.points_limit, null)
  assert.equal(key.model_access_mode, 'all')
})

test('Key model access GET returns mode, PATCH distinguishes omitted and empty offering ids', async () => {
  const body = { allowed_offering_ids: ['offering-old', 'offering-new'] }
  const keyModels = { ...body, model_access_mode: 'allowlist' }
  const { client, calls } = mockClient('user', [{ body: keyModels }, { status: 204 }, { status: 204 }, { status: 204 }])
  await assert.rejects(client.keyModels('private/key'), { status: 401 })
  client.setToken('user-session')
  const { signal } = new AbortController()
  assert.deepEqual(await client.keyModels('private/key', signal), keyModels)
  assert.equal(await client.updateKeyModels('private/key', body.allowed_offering_ids, signal), undefined)
  assert.equal(await client.updateKeyModels('private/key', undefined, signal, '75.123456'), undefined)
  assert.equal(await client.updateKeyModels('private/key', [], signal, ''), undefined)
  assert.deepEqual(calls.map(call => [call.method, call.url, call.headers.Authorization]), [
    ['GET', '/api/v1/api-keys/private%2Fkey/models', 'Bearer user-session'],
    ['PATCH', '/api/v1/api-keys/private%2Fkey/models', 'Bearer user-session'],
    ['PATCH', '/api/v1/api-keys/private%2Fkey/models', 'Bearer user-session'],
    ['PATCH', '/api/v1/api-keys/private%2Fkey/models', 'Bearer user-session'],
  ])
  assert.equal(calls[0].cache, 'no-store')
  assert.equal(calls[0].body, undefined)
  assert.deepEqual(JSON.parse(calls[1].body), body)
  assert.deepEqual(JSON.parse(calls[2].body), { points_limit: '75.123456' })
  assert.deepEqual(JSON.parse(calls[3].body), { allowed_offering_ids: [], points_limit: '' })
  assert.ok(calls[1].headers['Idempotency-Key'])
  assert.ok(calls.every(call => call.signal === signal))
})

test('public catalog uses authenticated read-only endpoint and preserves only server-approved response', async () => {
  const model = { id: 'public-model', name: '<script>alert(1)</script>', description: 'Approved', capability: 'image', parameters: { width: { minimum: 512 }, unsafe_nested: { upstream_model_id: 'private' } }, price: { unit: 'image', rule: 'reviewed', max_points: '12.000000' } }
  const { client, calls } = mockClient('user', [{ body: { items: [model] } }, { body: { items: [] } }])
  await assert.rejects(client.publicModels(), /请先登录/)
  client.setToken('user-session')
  assert.deepEqual((await client.publicModels()).items, [model])
  assert.deepEqual((await client.publicModels()).items, [])
  assert.deepEqual(calls.map(call => [call.method, call.url]), [['GET', '/api/v1/models'], ['GET', '/api/v1/models']])
  for (const call of calls) {
    assert.equal(call.headers.Authorization, 'Bearer user-session')
    assert.equal(call.headers['Idempotency-Key'], undefined)
    assert.equal(call.body, undefined)
    assert.equal(call.cache, 'no-store')
  }
})

test('model guide detail reads the current published model and bypasses cache', async () => {
  const model = { id: 'test model', capability: 'text', parameters: { max_output_tokens: { maximum: 234, default: 123 } } }
  const { client, calls } = mockClient('user', [{ body: model }])
  client.setToken('user-session')
  const signal = new AbortController().signal
  assert.deepEqual(await client.publicModel(model.id, signal), model)
  assert.equal(calls[0].url, '/api/v1/models/test%20model')
  assert.equal(calls[0].method, 'GET')
  assert.equal(calls[0].headers.Authorization, 'Bearer user-session')
  assert.equal(calls[0].signal, signal)
  assert.equal(calls[0].cache, 'no-store')
})

test('public catalog UI is separate from Key offerings and never renders review JSON or markup', () => {
  const source = readFileSync(new URL('../src/workspace/use-workspace.ts', import.meta.url), 'utf8')
  const catalog = readFileSync(new URL('../src/modules/public-models/index.vue', import.meta.url), 'utf8')
  assert.ok(catalog, 'dedicated public catalog section exists')
  assert.match(catalog, /publicModelsLoading/)
  assert.match(catalog, /publicModelsError/)
  assert.match(catalog, /publicModelsLoaded/)
  assert.match(catalog, /当前暂无上架模型/)
  const template = catalog.slice(catalog.indexOf('<template>'))
  assert.doesNotMatch(catalog, /v-html/)
  assert.doesNotMatch(template, /JSON\.stringify|\.price\?\.max_points|model\.parameters\s*\}\}|upstream_|test_(?:status|id|evidence)|markup_percent/)
  assert.match(source, /models\.value = modelPage\.items\.filter\(model => !!model\.offering_id\)/)
  assert.match(source, /function modelId\(model: Model\) \{ return model\.offering_id \|\| '' \}/)
})

test('public catalog cards show approved model copy and platform rates without connectivity metrics', () => {
  const catalog = readFileSync(new URL('../src/modules/public-models/index.vue', import.meta.url), 'utf8')
  const card = readFileSync(new URL('../src/modules/public-models/PublicModelCard.vue', import.meta.url), 'utf8')
  assert.match(catalog, /<PublicModelCard v-for="model in cards"[^>]*@details="openModel"/)
  assert.match(card, /props\.model\.description/)
  assert.match(card, /<ModelPrice :price="model.price"/)
  assert.doesNotMatch(card + catalog, /连通率|暂无统计/)
  assert.match(card, /@click="emit\('details', model\.id\)">查看详情/)
  assert.match(catalog, /售价仅供参考/)
  assert.doesNotMatch(card, /quoteFields|<a-form|公开参数名/)
})

test('public catalog uses platform-facing copy and makes no direct provider stats request', () => {
  const workspace = readFileSync(new URL('../src/workspace/use-workspace.ts', import.meta.url), 'utf8')
  const load = workspace.match(/async function loadPublicModels\(\) \{[\s\S]*?\n\}/)?.[0] ?? ''
  const catalog = readFileSync(new URL('../src/modules/public-models/index.vue', import.meta.url), 'utf8')
  assert.match(load, /await api\.publicModels\(\)/)
  assert.doesNotMatch(load, /upstreamModelStatistics|fetch\(/)
  assert.match(readFileSync(new URL('../src/modules/public-models/presentation.ts', import.meta.url), 'utf8'), /按实际用量结算；暂无法提供价格预估/)
  assert.match(catalog, /supplierCopy\.test\(value\)/)
  assert.doesNotMatch(catalog.slice(catalog.indexOf('<template>')), /AICost|上游|实际账单/i)
})

test('operator business endpoints require admin session and reversal idempotency', async () => {
  const { client, calls } = mockClient('admin', Array.from({ length: 3 }, () => ({ body: { items: [] } })))
  client.setToken('operator-session')
  await client.adminReferrals({ upstream_username: 'Alice' })
  await client.createActivationCode('1mo')
  await client.reverseRecharge('recharge-uuid', 'input error')
  assert.deepEqual(calls.map(call => call.url), ['/api/v1/admin/referrals?limit=20&upstream_username=Alice', '/api/v1/admin/activation-codes', '/api/v1/admin/recharges/recharge-uuid/reverse'])
  assert.deepEqual(JSON.parse(calls[2].body), { reason: 'input error' })
  assert.ok(calls[2].headers['Idempotency-Key'])
  assert.ok(validPoints('0.000001'))
  assert.ok(!validPoints('0.0000001'))
  assert.ok(!validPoints('0'))
})

test('operator referral filters encode dates, account and opaque cursor on authenticated GET', async () => {
  const cursor = 'opaque+/='
  const { client, calls } = mockClient('admin', [{ body: { items: [], next_cursor: cursor } }])
  await assert.rejects(client.adminReferrals({ upstream_username: 'A&B' }), /请先登录/)
  client.setToken('operator-session')
  assert.equal((await client.adminReferrals({ upstream_username: 'A&B', from: '2026-12-15T10:00', to: '2026-12-15T11:00' }, cursor)).next_cursor, cursor)
  const url = new URL(calls[0].url, 'https://example.invalid')
  assert.equal(url.pathname, '/api/v1/admin/referrals')
  assert.deepEqual([...url.searchParams.keys()], ['limit', 'upstream_username', 'from', 'to', 'cursor'])
  assert.equal(url.searchParams.get('limit'), '20')
  assert.equal(url.searchParams.get('upstream_username'), 'A&B')
  assert.equal(url.searchParams.get('cursor'), cursor)
  assert.equal(url.searchParams.get('from'), '2026-12-15T02:00:00.000Z')
  assert.equal(url.searchParams.get('to'), '2026-12-15T03:00:00.000Z')
  assert.equal(calls[0].method, 'GET')
  assert.equal(calls[0].body, undefined)
  assert.equal(calls[0].headers.Authorization, 'Bearer operator-session')
  assert.equal(calls[0].headers['Idempotency-Key'], undefined)
})

test('referral query validates time and paginates using submitted snapshot rather than edited form', () => {
  const source = readFileSync(new URL('../src/workspace/use-workspace.ts', import.meta.url), 'utf8')
  const view = readFileSync(new URL('../src/modules/admin-referrals/index.vue', import.meta.url), 'utf8')
  assert.match(source, /adminReferralFilters = ref<AdminReferralFilters>\(\{ upstream_username: '', from: '', to: '' \}\)/)
  assert.match(view, /v-model:value="state\.adminReferralFilters\.from" show-time/)
  assert.match(view, /v-model:value="state\.adminReferralFilters\.to" show-time/)
  assert.match(view, /@submit\.prevent="state.queryAdminReferrals"/)
  assert.match(view, /<a-button class="referral-query"[^>]*>查询<\/a-button>/)
  assert.doesNotMatch(view, /SearchOutlined|上海时间|UTC\+8|含开始，不含结束|referral-date-hint/)
  const query = source.split('async function queryAdminReferrals()')[1]?.split('async function loadModelDiagnostics()')[0]
  assert.ok(query)
  assert.match(query, /const draft = adminReferralFilters\.value/)
  assert.match(query, /referralLocalTime\(filters\.from/)
  assert.match(query, /referralLocalTime\(filters\.to/)
  assert.match(query, /from >= to/)
  assert.match(query, /await api\.adminReferrals\(filters\)\s*submittedReferralFilters\.value = filters/)
  const next = source.split('async function nextAdminReferrals()')[1]?.split('async function makeInvite()')[0]
  assert.match(next, /const cursor = adminReferralCursor\.value\s+const page = await api\.adminReferrals\(submittedReferralFilters\.value, cursor\)/)
  assert.match(next, /if \(revision !== adminReferralQueryRevision\.value\) return/)
  assert.doesNotMatch(next, /adminReferralFilters\.value/)
})

test('operator referral nodes open account details and link by UUID to user management', () => {
  const section = readFileSync(new URL('../src/modules/admin-referrals/index.vue', import.meta.url), 'utf8')
  const map = readFileSync(new URL('../src/modules/admin-referrals/ReferralMap.vue', import.meta.url), 'utf8')
  assert.doesNotMatch(section + map, /<a-table|<ul\b|<li\b|v-html|innerHTML/)
  assert.match(section, /@open-user="state.openReferralUser"/)
  assert.match(map, /@click="selectedId = node.id"/)
  assert.match(map, /<a-modal[^>]+:open="!!selected"/)
  assert.match(map, /formatTime\(selected\.boundAt\)/)
  assert.match(map, /emit\('open-user', selected\.id\)/)
})

test('wallet consumption and membership responses retain their public fields', async () => {
  const { client, calls } = mockClient('user', [{ body: { available_points: '1.000000', total_recharged_points: '1.000000', total_consumed_points: '0.000000', items: [] } }, { body: { active: false, expires_at: null, redeemed_count: 0 } }])
  client.setToken('user-session')
  const history = await client.consumption('cursor-uuid', 'image')
  const status = await client.membership()
  assert.equal(history.total_consumed_points, '0.000000')
  assert.equal(status.active, false)
  assert.deepEqual(calls.map(call => call.url), ['/api/v1/wallet/consumption?limit=20&cursor=cursor-uuid&type=image', '/api/v1/me/activation'])
})

test('Key model consumption filters its read and subsequent cursor', async () => {
  const { client, calls } = mockClient('user', [{ body: { items: [] } }, { body: { items: [] } }])
  client.setToken('user-session')
  await client.consumption('', '', '', '', 'key-id', 'offering-id')
  await client.consumption('last-job', 'text', '', '', 'key-id', 'offering-id')
  assert.deepEqual(calls.map(call => call.url), [
    '/api/v1/wallet/consumption?limit=20&api_key_id=key-id&offering_id=offering-id',
    '/api/v1/wallet/consumption?limit=20&cursor=last-job&type=text&api_key_id=key-id&offering_id=offering-id',
  ])
  assert.ok(calls.every(call => call.method === 'GET' && call.cache === 'no-store'))
})

test('activation history pages use scoped bearer GETs and opaque cursors', async () => {
  for (const [domain, method, path, token] of [
    ['user', 'redemptions', '/api/v1/me/activation-codes', 'owner-session'],
    ['admin', 'operatorCodes', '/api/v1/admin/activation-codes', 'operator-session'],
  ]) {
    const { client, calls } = mockClient(domain, [{ body: { items: [{ ID: 'first' }], next_cursor: 'cursor+/=' } }, { body: { items: [] } }])
    await assert.rejects(client[method](0), /请先登录/)
    client.setToken(token)
    const first = await client[method]()
    assert.equal(first.items[0].ID, 'first')
    assert.equal(first.next_cursor, 'cursor+/=')
    assert.deepEqual((await client[method](first.next_cursor)).items, [])
    assert.deepEqual(calls.map(call => [call.method, call.url]), [
      ['GET', `${path}?limit=20${domain === 'admin' ? '&cursor=' : ''}`],
      ['GET', `${path}?limit=20&cursor=cursor%2B%2F%3D`],
    ])
    for (const call of calls) {
      assert.equal(call.headers.Authorization, `Bearer ${token}`)
      assert.equal(call.headers['Idempotency-Key'], undefined)
      assert.equal(call.body, undefined)
    }
  }
})

test('operator activation list UI pages with scoped cursors and guards stale tab/session responses', () => {
  const source = readFileSync(new URL('../src/workspace/use-workspace.ts', import.meta.url), 'utf8')
  const inventory = readFileSync(new URL('../src/modules/admin-activations/index.vue', import.meta.url), 'utf8')
  const users = readFileSync(new URL('../src/modules/users/index.vue', import.meta.url), 'utf8')
  assert.match(source, /const operatorCodeOffset = ref\(0\)/)
  assert.match(source, /const operatorCodeHasMore = ref\(false\)/)
  assert.match(source, /async function loadOperatorCodes\(\)/)
  const next = source.split('async function moreOperatorCodes()')[1]?.split('\n}')[0]
  assert.ok(next, 'moreOperatorCodes exists')
  assert.match(next, /api\.operatorCodes\(cursor\)/)
  assert.match(next, /operatorCodes\.value\.push\(\.\.\.page\.items\)/)
  assert.match(next, /operatorCodeOffset\.value \+= page\.items\.length/)
  assert.match(next, /operatorCodeCursor\.value = page\.next_cursor \|\| ''/)
  assert.match(next, /epoch !== operatorCodeEpoch \|\| currentTab\.value !== '激活码' \|\| !profile\.value/)
  assert.match(source, /operatorCodeEpoch\+\+/)
  assert.match(inventory, /state\.operatorCodeHasMore[^>]*state\.moreOperatorCodes[^>]*>加载更多激活码/)
  assert.match(source, /operatorCodes\.value = \[\]; operatorCodeOffset\.value = 0; operatorCodeCursor\.value = ''/)
  assert.doesNotMatch(source, /更多记录功能待开发/)
  assert.match(users, /data-index="CodePrefix" title="码前缀"/)
  assert.match(users, /state\.userActivationHasMore[^>]*state\.moreUserActivations[^>]*>加载更多激活记录/)
  assert.match(inventory, /<code v-if="record\.Code">\{\{ record\.Code \}\}<\/code><span[^>]*>\{\{ record\.Prefix \}\}（仅前缀）/)
  assert.doesNotMatch(source, /\{\{ code\.code \}\}/)
  assert.match(inventory, /v-if="state\.freshActivation"/)
  assert.match(source, /userActivationHasMore.*moreUserActivations/)
})

test('operator exports Excel with bearer, no request body, and validates the download type', async () => {
  const mime = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
  const requests = []
  const client = new ApiClient('admin', async (url, init) => {
    requests.push({ url, init })
    return new Response(requests.length === 1 ? new Uint8Array([0x50, 0x4b, 0x03, 0x04]) : '{}', { headers: { 'Content-Type': requests.length === 1 ? mime : 'application/json' } })
  })
  await assert.rejects(client.exportOperatorCodes(), /请先登录/)
  client.setToken('operator-session')
  const signal = new AbortController().signal
  const file = await client.exportOperatorCodes(signal)
  assert.deepEqual([...new Uint8Array(await file.arrayBuffer())], [0x50, 0x4b, 0x03, 0x04])
  assert.equal(file.type, mime)
  assert.equal(requests[0].url, '/api/v1/admin/activation-codes/export')
  assert.equal(requests[0].init.method, 'GET')
  assert.equal(requests[0].init.headers.Authorization, 'Bearer operator-session')
  assert.equal(requests[0].init.body, undefined)
  assert.equal(requests[0].init.signal, signal)
  await assert.rejects(client.exportOperatorCodes(), /服务器未返回 Excel 文件/)
})

test('owner Key secret uses an authenticated, uncached request for one key id', async () => {
  const { client, calls } = mockClient('user', [
    { body: { items: [{ key_id: 'key/with spaces', prefix: 'sk-public-prefix' }] } },
    { body: { secret: 'sk-demo-full-secret' } },
    { status: 404, body: { error: { code: 'NOT_FOUND' } } },
  ])
  await assert.rejects(client.keySecret('key/with spaces'), { status: 401 })
  client.setToken('owner-session')
  const { signal } = new AbortController()
  const list = await client.keys()
  assert.equal('secret' in list.items[0], false)
  assert.deepEqual(await client.keySecret(list.items[0].key_id, signal), { secret: 'sk-demo-full-secret' })
  await assert.rejects(client.keySecret('legacy-key'), { status: 404, code: 'NOT_FOUND' })
  assert.deepEqual(calls.map(({ method, url }) => [method, url]), [
    ['GET', '/api/v1/api-keys'],
    ['GET', '/api/v1/api-keys/key%2Fwith%20spaces/secret'],
    ['GET', '/api/v1/api-keys/legacy-key/secret'],
  ])
  for (const call of calls.slice(1)) {
    assert.equal(call.headers.Authorization, 'Bearer owner-session')
    assert.equal(call.cache, 'no-store')
    assert.equal(call.body, undefined)
  }
  assert.equal(calls[1].signal, signal)
})

test('owner Key job history uses safe summary and opaque cursor without writes', async () => {
  const item = { id: 'job-1', public_model_id: 'model-1', type: 'text', status: 'succeeded', created_at: '2026-12-15T00:00:00Z', charged_points: '1.000000', refunded_points: '0.000000' }
  const cursor = 'opaque+/='
  const { client, calls } = mockClient('user', [
    { body: { items: [item], next_cursor: cursor } },
    { body: { items: [], next_cursor: '' } },
  ])
  await assert.rejects(client.keyJobs('key-1'), /请先登录/)
  client.setToken('owner-session')
  const first = await client.keyJobs('key/with spaces')
  assert.deepEqual(first.items, [item])
  assert.deepEqual(Object.keys(first.items[0]).sort(), ['charged_points', 'created_at', 'id', 'public_model_id', 'refunded_points', 'status', 'type'])
  assert.equal(first.next_cursor, cursor)
  assert.deepEqual((await client.keyJobs('key/with spaces', cursor)).items, [])
  assert.deepEqual(calls.map(c => [c.method, c.url]), [
    ['GET', '/api/v1/api-keys/key%2Fwith%20spaces/jobs?limit=20'],
    ['GET', '/api/v1/api-keys/key%2Fwith%20spaces/jobs?limit=20&cursor=opaque%2B%2F%3D'],
  ])
  for (const call of calls) {
    assert.equal(call.headers.Authorization, 'Bearer owner-session')
    assert.equal(call.headers['Idempotency-Key'], undefined)
    assert.equal(call.body, undefined)
  }
})

test('operator user detail recharge and activation use scoped admin paths', async () => {
  const { client, calls } = mockClient('admin', Array.from({ length: 5 }, () => ({ body: { items: [] } })))
  client.setToken('operator-session')
  await client.adminUsers('Alice & Bob', '20')
  await client.adminUser('user-uuid')
  await client.adminUserActivations('user-uuid', 'cursor-20')
  await client.rechargeUser('user-uuid', 'Alice', '0.000001', 'manual credit')
  await client.bindActivation('user-uuid', '1mo')
  assert.deepEqual(calls.map(call => call.url), [
    '/api/v1/admin/users?limit=20&search=Alice%20%26%20Bob&cursor=20',
    '/api/v1/admin/users/user-uuid',
    '/api/v1/admin/users/user-uuid/activation-codes?limit=20&cursor=cursor-20',
    '/api/v1/admin/users/user-uuid/recharge',
    '/api/v1/admin/users/user-uuid/activation-codes',
  ])
  assert.deepEqual(JSON.parse(calls[3].body), { username: 'Alice', points: '0.000001', reason: 'manual credit' })
  assert.deepEqual(JSON.parse(calls[4].body), { duration: '1mo' })
  assert.equal(calls[3].headers.Authorization, 'Bearer operator-session')
  assert.ok(calls[3].headers['Idempotency-Key'])
})

test('operator user detail reads the exact net recharge total without caching', async () => {
  const controller = new AbortController()
  const { client, calls } = mockClient('admin', [{ body: { id: 'user-uuid', total_recharged_points: '123.456789' } }])
  client.setToken('operator-session')
  const user = await client.adminUser('user-uuid', controller.signal)
  assert.equal(user.total_recharged_points, '123.456789')
  assert.equal(calls[0].url, '/api/v1/admin/users/user-uuid')
  assert.equal(calls[0].method, 'GET')
  assert.equal(calls[0].headers.Authorization, 'Bearer operator-session')
  assert.equal(calls[0].signal, controller.signal)
  assert.equal(calls[0].cache, 'no-store')
})

test('recharge record filters encode timestamps and monetary strings without floats', async () => {
  const { client, calls } = mockClient('admin', [{ body: { items: [], next_cursor: '' } }])
  client.setToken('operator-session')
  await client.adminRecharges({ username: 'A&B', from: '2026-12-15T10:00', to: '2026-12-15T11:00', amount_min: '0.000001', source: 'manual' }, '20')
  const url = new URL(calls[0].url, 'https://example.invalid')
  assert.equal(url.pathname, '/api/v1/admin/recharges')
  assert.equal(url.searchParams.get('username'), 'A&B')
  assert.equal(url.searchParams.get('amount_min'), '0.000001')
  assert.equal(url.searchParams.get('source'), 'manual')
  assert.equal(url.searchParams.get('cursor'), '20')
  assert.match(url.searchParams.get('from'), /^2026-12-15T\d\d:00:00\.000Z$/)
})

test('owner-scoped generation list and detail only make authenticated GET requests', async () => {
  const item = { id: '00000000-0000-0000-0000-000000000001', type: 'image', model: 'Image', status: 'succeeded', charged_points: '1.000000', created_at: '2026-12-15T00:00:00Z', updated_at: '2026-12-15T00:01:00Z', download_available: false }
  const cursor = userGenerationCursor
  const { client, calls } = mockClient('user', [{ body: { items: [item], next_cursor: cursor } }, { body: item }])
  client.setToken('owner-session')
  const page = await client.generations('image', cursor)
  assert.equal(page.items[0].download_available, false)
  assert.equal(page.next_cursor, cursor)
  assert.equal((await client.generation(item.id)).id, item.id)
  assert.deepEqual(calls.map(call => [call.method, call.url]), [
    ['GET', `/api/v1/generations?${new URLSearchParams({ limit: '20', type: 'image', cursor })}`],
    ['GET', `/api/v1/generations/${item.id}`],
  ])
  const url = new URL(calls[0].url, 'https://example.invalid')
  assert.equal(url.searchParams.get('cursor'), cursor)
  assert.deepEqual([...url.searchParams.keys()], ['limit', 'type', 'cursor'])
  assert.equal(url.searchParams.get('type'), 'image')
  assert.equal(url.searchParams.has('username'), false)
  assert.equal(url.searchParams.has('status'), false)
  assert.notEqual(url.searchParams.get('cursor'), adminGenerationCursor)
  for (const call of calls) {
    assert.equal(call.headers.Authorization, 'Bearer owner-session')
    assert.equal(call.headers['Idempotency-Key'], undefined)
    assert.equal(call.body, undefined)
  }
})

test('user status and download filters pass through without altering global counts or the cursor', async () => {
  const status_counts = { succeeded: 37, running: 5 }
  const { client, calls } = mockClient('user', [{ body: { items: [], status_counts, next_cursor: userGenerationCursor } }])
  client.setToken('owner-session')
  const result = await client.generations('image', userGenerationCursor, 'succeeded', true)
  assert.deepEqual(result.status_counts, status_counts)
  assert.equal(result.next_cursor, userGenerationCursor)
  const query = new URL(calls[0].url, 'https://example.invalid').searchParams
  assert.equal(query.get('status'), 'succeeded')
  assert.equal(query.get('download_available'), 'true')
  assert.equal(query.get('cursor'), userGenerationCursor)
})

test('operator media detail is a cancellable operator-only read', async () => {
  const detail = { id: 'job/one', type: 'video', can_close: true, can_manually_settle: false, details: { requested_fps: 60, reference_video_count: 1 } }
  const operator = mockClient('admin', [{ body: detail }])
  const user = mockClient('user', [])
  operator.client.setToken('operator-session')
  user.client.setToken('owner-session')
  const { signal } = new AbortController()
  assert.deepEqual(await operator.client.adminMediaDetail(detail.id, signal), detail)
  assert.equal(operator.calls[0].url, '/api/v1/admin/generations/job%2Fone')
  assert.equal(operator.calls[0].method, 'GET')
  assert.equal(operator.calls[0].headers.Authorization, 'Bearer operator-session')
  assert.equal(operator.calls[0].body, undefined)
  assert.equal(operator.calls[0].signal, signal)
  assert.equal(operator.calls[0].cache, 'no-store')
  await assert.rejects(user.client.adminMediaDetail(detail.id), error => error.status === 404)
  assert.equal(user.calls.length, 0)
})

test('operator refund sends only a reason and retains exact decimal strings', async () => {
  const result = { id: 'job/one', refund_amount: '10.000100', refunded_points: '11.000100', replayed: false }
  const { client, calls } = mockClient('admin', [{ body: result }])
  client.setToken('operator-session')
  assert.deepEqual(await client.refundGeneration(result.id, '测试原因'), result)
  assert.equal(calls[0].url, '/api/v1/admin/generations/job%2Fone/refund')
  assert.equal(calls[0].method, 'POST')
  assert.deepEqual(JSON.parse(calls[0].body), { reason: '测试原因' })
  assert.equal(calls[0].headers.Authorization, 'Bearer operator-session')
  assert.equal(refundablePoints('90071992547409.123401', '90071992547409.123400'), '0.000001')
  assert.equal(refundablePoints('10.000000', '10.000000'), '0')
  assert.equal(formatActualCharge({ actual_charged_points: '10.100000', status: 'succeeded' }), '10.1')
  assert.equal(formatActualCharge({ actual_charged_points: '1.482624', refunded_points: '1.481142', status: 'succeeded' }), '0.001482')
  assert.equal(formatActualCharge({ actual_charged_points: '2.762864', refunded_points: '2.760102', status: 'succeeded' }), '0.002762')
  assert.equal(formatActualCharge({ actual_charged_points: '10.100000', refunded_points: '10.100000', status: 'succeeded' }), '0')
  assert.equal(formatActualCharge({ actual_charged_points: null, refunded_points: '1', status: 'running' }), '—')
  assert.equal(formatActualCharge({ actual_charged_points: null, status: 'failed' }), '—')
  assert.equal(formatActualCharge({ actual_charged_points: null, status: 'failed', settlement_status: 'awaiting_evidence' }), '—')
  assert.equal(formatActualCharge({ actual_charged_points: null, status: 'failed', settlement_status: 'not_applicable' }), '未扣费')
  assert.equal(formatActualCharge({ actual_charged_points: '0.000000', status: 'failed', settlement_status: 'settled' }), '0')
  assert.equal(formatActualCharge({ actual_charged_points: null, status: 'running' }), '—')
})

test('operator close encodes the task ID and sends only a reason, preserving the close receipt', async () => {
  const receipt = { id: 'job/one', status: 'expired', status_reason: 'operator_closed', replayed: true }
  const operator = mockClient('admin', [{ body: receipt }])
  const user = mockClient('user', [])
  operator.client.setToken('operator-session')
  assert.deepEqual(await operator.client.closeGeneration(receipt.id, '上游无回执'), receipt)
  assert.equal(operator.calls[0].url, '/api/v1/admin/generations/job%2Fone/close')
  assert.equal(operator.calls[0].method, 'POST')
  assert.deepEqual(JSON.parse(operator.calls[0].body), { reason: '上游无回执' })
  assert.equal(operator.calls[0].headers.Authorization, 'Bearer operator-session')
  await assert.rejects(user.client.closeGeneration(receipt.id, '不允许'), { status: 404 })
  assert.equal(user.calls.length, 0)
})

test('operator generation filters pass RFC3339 dates and server pagination cursor without mutation', async () => {
  const cursor = adminGenerationCursor
  const { client, calls } = mockClient('admin', [{ body: { items: [], next_cursor: cursor } }])
  client.setToken('operator-session')
  const page = await client.adminGenerations({ username: 'Alice_1', type: 'video', status: 'running', from: '2026-12-15T10:00', to: '2026-12-15T11:00' }, cursor)
  assert.equal(page.next_cursor, cursor)
  const url = new URL(calls[0].url, 'https://example.invalid')
  assert.equal(url.pathname, '/api/v1/admin/generations')
  assert.equal(url.searchParams.get('limit'), '20')
  assert.equal(url.searchParams.get('cursor'), cursor)
  assert.ok(url.searchParams.toString().includes(new URLSearchParams({ cursor }).toString()))
  assert.equal(url.searchParams.get('username'), 'Alice_1')
  assert.equal(url.searchParams.get('type'), 'video')
  assert.equal(url.searchParams.get('status'), 'running')
  assert.equal(url.pathname.startsWith('/api/v1/admin/'), true)
  assert.notEqual(url.searchParams.get('cursor'), userGenerationCursor)
  assert.deepEqual([...url.searchParams.keys()], ['limit', 'username', 'type', 'status', 'from', 'to', 'cursor'])
  assert.match(url.searchParams.get('from'), /^2026-12-15T\d\d:00:00\.000Z$/)
  assert.match(url.searchParams.get('to'), /^2026-12-15T\d\d:00:00\.000Z$/)
  assert.equal(calls[0].method, 'GET')
  assert.equal(calls[0].body, undefined)
  assert.equal(calls[0].headers.Authorization, 'Bearer operator-session')
})

test('operator model failure drill-down sends an exact model ID and original bounds', async () => {
  const { client, calls } = mockClient('admin', [{ body: { items: [] } }])
  client.setToken('operator-session')
  const filters = { model_id: 'Vendor/Model+1', status: 'failed', from: '2026-12-15T10:00:01.123456+08:00', to: '2026-12-22T02:00:00Z' }
  await client.adminGenerations(filters)
  const url = new URL(calls[0].url, 'https://example.invalid')
  assert.equal(url.pathname, '/api/v1/admin/generations')
  assert.deepEqual(Object.fromEntries(url.searchParams), { limit: '20', ...filters })
})

test('operator generation filters serialize billing status and only enabled delivery review', async () => {
  const { client, calls } = mockClient('admin', [{ body: { items: [] } }, { body: { items: [] } }])
  client.setToken('operator-session')
  await client.adminGenerations({ settlement_status: 'awaiting_bill', needs_review: true }, 'next')
  await client.adminGenerations({ settlement_status: '', needs_review: false })
  const params = index => Object.fromEntries(new URL(calls[index].url, 'https://example.invalid').searchParams)
  assert.deepEqual(params(0), { limit: '20', settlement_status: 'awaiting_bill', needs_review: 'true', cursor: 'next' })
  assert.deepEqual(params(1), { limit: '20' })
})

test('operator model diagnostics are authenticated read-only requests and preflight encodes ID', async () => {
  const { client, calls } = mockClient('admin', [
    { body: { items: [{ offering_id: 'offering-1', missing: ['matching_real_test'] }] } },
    { body: { items: [{ id: 'snapshot-1', offering_count: 0 }] } },
    { body: { items: [], published_automatically: false } },
    { body: { offering_id: 'offering-1', missing: ['matching_real_test'] } },
  ])
  await assert.rejects(client.modelReviewGaps(), /请先登录/)
  client.setToken('operator-session')
  assert.deepEqual((await client.modelReviewGaps()).items[0].missing, ['matching_real_test'])
  assert.equal((await client.pendingModelSnapshots()).items[0].offering_count, 0)
  assert.equal((await client.upstreamModels()).published_automatically, false)
  await client.modelPreflight('id/with spaces')
  assert.deepEqual(calls.map(call => [call.method, call.url]), [
    ['GET', '/api/v1/admin/model-reviews/gaps?limit=20'],
    ['GET', '/api/v1/admin/model-reviews/pending-snapshots?limit=20'],
    ['GET', '/api/v1/admin/upstream/models'],
    ['GET', '/api/v1/admin/model-reviews/offerings/id%2Fwith%20spaces/preflight'],
  ])
  for (const call of calls) {
    assert.equal(call.headers.Authorization, 'Bearer operator-session')
    assert.equal(call.headers['Idempotency-Key'], undefined)
    assert.equal(call.body, undefined)
  }
})

test('quote fetches parameter limits and submits only model and parameters', async () => {
  const spec = { parameters: { count: { maximum: 4 }, size: { values: ['1024x1024'] } } }
  const quote = { id: 'quote-1', model_id: 'model/1', quoted_points: '2.000000', max_points: '4.000000', expires_at: '2026-12-16T04:00:00Z' }
  const { client, calls } = mockClient('user', [{ body: spec }, { status: 201, body: quote }])
  client.setToken('user-session')
  assert.deepEqual(await client.quoteParameters('model/1'), spec)
  const input = { model_id: 'model/1', parameters: { count: 2, size: '1024x1024' } }
  assert.deepEqual(await client.createQuote(input), quote)
  assert.deepEqual(calls.map(call => [call.method, call.url, call.body && JSON.parse(call.body)]), [
    ['GET', '/api/v1/models/model%2F1/quote-parameters', undefined],
    ['POST', '/api/v1/quotes', input],
  ])
  for (const call of calls) assert.equal(call.headers.Authorization, 'Bearer user-session')
})

test('statement video quote preserves the selected catalog estimate separately from the reserve', async () => {
  const quote = { id: 'quote-1', model_id: 'model-1', quoted_points: '0.589500', reserve_points: '0.312190',
    catalog_estimated_points: '0.312187', provisional: true, expires_at: '2026-12-16T04:00:00Z' }
  const { client, calls } = mockClient('user', [{ status: 201, body: quote }])
  client.setToken('user-session')
  const input = { model_id: 'model-1', parameters: { count: 5, resolution: '768p' } }
  assert.deepEqual(await client.createQuote(input), quote)
  assert.deepEqual(JSON.parse(calls[0].body), input)
})

test('generation submits the quoted media payload with the same idempotency key on retry', async () => {
  const result = { job_id: 'job-1' }
  const { client, calls } = mockClient('user', [{ body: result }, { body: result }])
  const input = { model_id: 'model-1', capability: 'video_generation', quote_id: 'quote-1', body: { prompt: '场景', seconds: 5 } }
  await assert.rejects(client.submitMediaGeneration(input, 'retry-key'), /请先登录/)
  client.setToken('user-session')
  assert.deepEqual(await client.submitMediaGeneration(input, 'retry-key'), result)
  assert.deepEqual(await client.submitMediaGeneration(input, 'retry-key'), result)
  for (const call of calls) {
    assert.equal(call.url, '/api/v1/generations')
    assert.equal(call.method, 'POST')
    assert.equal(call.headers.Authorization, 'Bearer user-session')
    assert.equal(call.headers['Idempotency-Key'], 'retry-key')
    assert.deepEqual(JSON.parse(call.body), input)
  }
  assert.equal(calls.length, 2)
})

test('generation preserves authenticated SSE and requests result URLs', async () => {
  const stream = 'event: result\ndata: {"job_id":"job-1"}\n\n'
  const replies = [
    new Response(stream, { headers: { 'Content-Type': 'text/event-stream; charset=utf-8' } }),
    new Response(null, { status: 204 }),
    new Response('{"url":"https://assets.example.com/video.mp4"}', { headers: { 'Content-Type': 'application/json' } }),
  ]
  const calls = []
  const client = new ApiClient('user', async (url, init) => { calls.push({ url, ...init }); return replies.shift() })
  client.setToken('user-session')
  const input = { model_id: 'model-1', capability: 'text', body: { stream: true, messages: [] } }
  const signal = new AbortController().signal
  assert.equal(await new Response(await client.streamTextGeneration(input, 'text-key', signal)).text(), stream)
  assert.deepEqual(JSON.parse(calls[0].body), input)
  assert.equal(calls[0].signal, signal)
  assert.equal(calls[0].headers['Idempotency-Key'], 'text-key')
  await client.refreshGeneration('job/1')
  assert.deepEqual(await client.generationURL('job/1'), { url: 'https://assets.example.com/video.mp4' })
  assert.deepEqual(calls.map(call => [call.method, call.url, call.headers.Accept]), [
    ['POST', '/api/v1/generations', 'text/event-stream'],
    ['POST', '/api/v1/generations/job%2F1/refresh', 'application/json'],
    ['GET', '/api/v1/generations/job%2F1/url', 'application/json'],
  ])
  for (const call of calls) assert.equal(call.headers.Authorization, 'Bearer user-session')
})

test('operator listing sends only the offering availability request', async () => {
  const { client, calls } = mockClient('admin', [{ body: {} }, { body: {} }])
  client.setToken('operator-session')
  await client.setUpstreamOfferingEnabled('offering/1', true)
  await client.setUpstreamOfferingEnabled('offering/1', false)
  assert.deepEqual(calls.map(call => [call.method, call.url, JSON.parse(call.body)]), [
    ['PATCH', '/api/v1/admin/upstream/models/offerings/offering%2F1', { enabled: true }],
    ['PATCH', '/api/v1/admin/upstream/models/offerings/offering%2F1', { enabled: false }],
  ])
  for (const call of calls) assert.equal(call.headers.Authorization, 'Bearer operator-session')
})

test('operator test import sends evidence for the bound snapshot and returns candidate IDs', async () => {
  const receipt = { capability_id: 'cap-1', test_id: 'test-1' }
  const { client, calls } = mockClient('admin', [{ status: 201, body: receipt }])
  const input = {
    source_snapshot_id: 'snapshot-1', capability_id: 'cap-1', tested_at: '2026-12-16T04:00:00Z',
    upstream_request_id: 'request-1', source_reference: 'test-run-1', evidence_summary: '图片结果及用量已核对',
    parameters_summary: { count: 1 }, usage_reconciled: true, result_verified: true,
  }
  await assert.rejects(client.importModelTest('offering/1', input), /请先登录/)
  client.setToken('operator-session')
  assert.deepEqual(await client.importModelTest('offering/1', input), receipt)
  assert.equal(calls.length, 1)
  assert.equal(calls[0].method, 'POST')
  assert.equal(calls[0].url, '/api/v1/admin/model-reviews/offerings/offering%2F1/tests')
  assert.equal(calls[0].headers.Authorization, 'Bearer operator-session')
  assert.deepEqual(JSON.parse(calls[0].body), input)
})

test('operator upstream sync sends no payload, price, or publish request', async () => {
  const { client, calls } = mockClient('admin', [{ status: 201, body: { snapshot_id: 'snapshot-1', catalog_version: 'v1', model_count: 3, published_automatically: false } }])
  client.setToken('operator-session')
  const result = await client.syncUpstreamModels()
  assert.equal(result.published_automatically, false)
  assert.deepEqual(Object.keys(result).sort(), ['catalog_version', 'model_count', 'published_automatically', 'snapshot_id'])
  assert.deepEqual(calls.map(call => [call.method, call.url]), [['POST', '/api/v1/admin/upstream/models/sync']])
  assert.equal(calls[0].body, undefined)
  assert.equal(calls[0].headers.Authorization, 'Bearer operator-session')
  assert.ok(calls[0].headers['Idempotency-Key'])
})

test('operator can read the selected channel visibility', async () => {
  const { client, calls } = mockClient('admin', [{ status: 200, body: { model_ids: ['candidate'] } }])
  client.setToken('operator-session')
  assert.deepEqual(await client.upstreamModelVisibility('aicost-v2'), { model_ids: ['candidate'] })
  assert.deepEqual(calls.map(call => [call.method, call.url]), [['GET', '/api/v1/admin/upstream/models/visibility?exit=aicost-v2']])
  assert.equal(calls[0].headers.Authorization, 'Bearer operator-session')
})

test('review migration and upstream configuration errors retain safe diagnostic codes', async () => {
  const { client } = mockClient('admin', [
    { status: 503, body: { error: { code: 'REVIEW_UNAVAILABLE', message: '模型审核存储尚不可用' } } },
    { status: 503, body: { error: { code: 'UPSTREAM_UNCONFIGURED', message: '尚未配置上游目录凭据' } } },
  ])
  client.setToken('operator-session')
  await assert.rejects(client.pendingModelSnapshots(), error => error instanceof ApiError && error.code === 'REVIEW_UNAVAILABLE')
  await assert.rejects(client.syncUpstreamModels(), error => error instanceof ApiError && error.code === 'UPSTREAM_UNCONFIGURED')
})

test('point code batches, redemption and filtered exports use their own authenticated routes', async () => {
  const admin = mockClient('admin', [{ status: 201, body: { items: [] } }, { status: 201, body: { items: [] } }])
  admin.client.setToken('operator-session')
  await admin.client.createPointCodes('12.345678', '7d', 3, 'point-batch-key')
  await admin.client.createActivationBatch('1mo', 2, 'activation-batch-key')
  assert.equal(admin.calls[0].url, '/api/v1/admin/point-codes')
  assert.deepEqual(JSON.parse(admin.calls[0].body), { points: '12.345678', duration: '7d', count: 3 })
  assert.equal(admin.calls[0].headers['Idempotency-Key'], 'point-batch-key')
  assert.equal(admin.calls[1].url, '/api/v1/admin/activation-codes')
  assert.deepEqual(JSON.parse(admin.calls[1].body), { duration: '1mo', count: 2 })
  const user = mockClient('user', [{ body: { points: '12.345678' } }])
  user.client.setToken('user-session')
  await user.client.redeemPoints('P-ABCDEFGHIJ')
  assert.equal(user.calls[0].url, '/api/v1/point-codes/redeem')
  assert.equal(user.calls[0].headers.Authorization, 'Bearer user-session')
  const downloads = []
  const exporter = new ApiClient('admin', async (url, init) => {
    downloads.push({ url, init })
    return new Response(new Uint8Array([0x50, 0x4b]), { headers: { 'Content-Type': 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet' } })
  })
  exporter.setToken('operator-session')
  await exporter.exportPointCodes('redeemed')
  await exporter.exportOperatorCodes(undefined, 'unused')
  assert.deepEqual(downloads.map(item => item.url), [
    '/api/v1/admin/point-codes/export?status=redeemed',
    '/api/v1/admin/activation-codes/export?status=unused',
  ])
})
