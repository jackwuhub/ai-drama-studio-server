import { strict as assert } from 'node:assert'
import { test } from 'node:test'
import { ApiClient, ApiError } from '../src/api/client.ts'
import { SensitiveAttempt } from '../src/shared/sensitive-attempt.ts'
import { computePackagePrice, money, nativePaymentCode, parseHundredths } from '../src/modules/payment/presentation.ts'

const base = 'https://payment.test'
const price = { name: '积分包', points: 100, basePriceFen: 990, markupBps: 100, enabled: true, sort: 0 }

function harness(domain, responses) {
  const calls = []
  const client = new ApiClient(domain, async (input, init) => {
    const url = new URL(input)
    calls.push({ path: url.pathname, query: Object.fromEntries(url.searchParams), method: init.method,
      payload: init.body == null ? undefined : JSON.parse(init.body), auth: init.headers.Authorization,
      key: init.headers['Idempotency-Key'], cache: init.cache, signal: init.signal })
    const [status, payload] = responses.shift()
    return status === 204 ? new Response(null, { status }) : Response.json(payload, { status })
  }, base, undefined, false)
  client.setToken(`${domain}-fixture`)
  return { client, calls }
}

test('buyer transport reads own history and retries the exact 202 Native order with the same key', async () => {
  const order = { id: 'order', packageId: 'package', status: 'pending' }
  const { client, calls } = harness('user', [[200, { enabled: true }], [200, { items: [] }], [202, order], [201, order], [200, { items: [], next_cursor: '40' }], [200, order]])
  assert.deepEqual(await client.paymentStatus(), { enabled: true })
  await client.rechargePackages()
  const attempt = new SensitiveAttempt()
  const key = attempt.keyFor({ packageId: 'package' })
  assert.deepEqual(await client.createPaymentOrder('package', key), order)
  assert.equal(attempt.keyFor({ packageId: 'package' }), key)
  assert.throws(() => attempt.keyFor({ packageId: 'another' }))
  await client.createPaymentOrder('package', key)
  await client.paymentOrders('20')
  const signal = new AbortController().signal
  await client.paymentOrder('opaque/id', signal)
  assert.deepEqual(calls.map(({ path, method, auth }) => [path, method, auth]), [
    ['/api/v1/payments/status', 'GET', undefined], ['/api/v1/me/recharge-packages', 'GET', 'Bearer user-fixture'],
    ['/api/v1/me/payment-orders', 'POST', 'Bearer user-fixture'], ['/api/v1/me/payment-orders', 'POST', 'Bearer user-fixture'],
    ['/api/v1/me/payment-orders', 'GET', 'Bearer user-fixture'], ['/api/v1/me/payment-orders/opaque%2Fid', 'GET', 'Bearer user-fixture'],
  ])
  assert.deepEqual(calls[2], calls[3])
  assert.deepEqual(calls[2].payload, { packageId: 'package' })
  assert.equal(calls[2].key, key)
  assert.deepEqual(calls[4].query, { limit: '20', cursor: '20' })
  for (const index of [0, 1, 4, 5]) assert.equal(calls[index].cache, 'no-store')
  assert.equal(calls[5].signal, signal)
})

test('operator transport writes package inputs and integer cents; order filters and detail are scoped', async () => {
  const pkg = { id: 'pack', ...price, priceFen: 1000 }
  const order = { id: 'one' }
  const refund = { id: 'refund', status: 'pending', amountFen: 101, points: '10.100000' }
  const { client, calls } = harness('admin', [[200, { items: [pkg] }], [200, pkg], [200, pkg], [200, { items: [order] }], [200, order], [200, order], [202, refund], [409, { error: { code: 'INSUFFICIENT_POINTS', message: '可用积分不足' } }]])
  await client.adminPaymentPackages()
  assert.deepEqual(await client.createPaymentPackage(price), pkg)
  await client.updatePaymentPackage('pack/id', price)
  await client.adminPaymentOrders({ username: 'demo', order_no: 'one', status: 'paid', from: '2026-12-21T12:00:00', to: '2026-12-22T12:00:00' }, '20')
  await client.adminPaymentOrder('one')
  await client.refreshPaymentOrder('one')
  assert.deepEqual(await client.refundPaymentOrder('one', 101, 'same-refund'), refund)
  await assert.rejects(client.refundPaymentOrder('one', 101, 'same-refund'), error => error instanceof ApiError && error.code === 'INSUFFICIENT_POINTS')
  assert.deepEqual(calls.map(({ path, method }) => [path, method]), [
    ['/api/v1/admin/payment-packages', 'GET'], ['/api/v1/admin/payment-packages', 'POST'], ['/api/v1/admin/payment-packages/pack%2Fid', 'PATCH'],
    ['/api/v1/admin/payment-orders', 'GET'], ['/api/v1/admin/payment-orders/one', 'GET'], ['/api/v1/admin/payment-orders/one/refresh', 'POST'],
    ['/api/v1/admin/payment-orders/one/refunds', 'POST'], ['/api/v1/admin/payment-orders/one/refunds', 'POST'],
  ])
  assert.ok(calls.every(call => call.auth === 'Bearer admin-fixture'))
  assert.deepEqual(calls[1].payload, price)
  assert.deepEqual(calls[2].payload, price)
  assert.deepEqual(calls[3].query, { limit: '20', cursor: '20', username: 'demo', order_no: 'one', status: 'paid', from: '2026-12-21T04:00:00.000Z', to: '2026-12-22T04:00:00.000Z' })
  assert.equal(calls[5].payload, undefined)
  assert.deepEqual(calls[6].payload, { amountFen: 101 })
  assert.equal(calls[6].key, 'same-refund')
})

test('operator transport deletes a package with authentication and no request body', async () => {
  const { client, calls } = harness('admin', [[204]])
  await client.deletePaymentPackage('pack/id')
  assert.deepEqual(calls.map(({ path, method, auth, payload }) => ({ path, method, auth, payload })), [
    { path: '/api/v1/admin/payment-packages/pack%2Fid', method: 'DELETE', auth: 'Bearer admin-fixture', payload: undefined },
  ])
})

test('Native QR display requires an unexpired pending WeChat code; cents never pass through floating input arithmetic', () => {
  const now = Date.parse('2026-12-21T04:00:00Z')
  const codeUrl = 'weixin://wxpay/bizpayurl/up?pr=synthetic&groupid=00'
  const order = { status: 'pending', expiresAt: '2026-12-21T04:15:00Z', codeUrl }
  assert.equal(nativePaymentCode(order, now), codeUrl)
  assert.equal(nativePaymentCode({ ...order, codeUrl: 'weixin://wxpay/bizpayurl?pr=local' }, now), 'weixin://wxpay/bizpayurl?pr=local')
  for (const patch of [{ status: 'paid' }, { expiresAt: '2026-12-21T04:00:00Z' }, { expiresAt: '' }, { codeUrl: 'https://other.test' },
    { codeUrl: 'weixin://wxpay/bizpayurl?pr=' }, { codeUrl: 'weixin://wxpay/bizpayurl?pr=local#extra' }]) {
    assert.equal(nativePaymentCode({ ...order, ...patch }, now), '')
  }
  assert.equal(parseHundredths('2.05'), 205)
  assert.equal(parseHundredths('0.00', true), 0)
  for (const value of ['0', '0.00', '2.005', '-1', '1e3', '9007199254740992']) assert.equal(parseHundredths(value), null)
  assert.equal(computePackagePrice(101, 5000), 152)
  assert.equal(money(101), '¥1.01')
})
