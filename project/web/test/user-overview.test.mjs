import assert from 'node:assert/strict'
import { test } from 'node:test'
import { ApiClient } from '../src/api/client.ts'
import { trendPlot } from '../src/modules/overview/trend.ts'
import { inProgressCount } from '../src/modules/generations/status.ts'
import { dashboardBucketLabel, periodChange, sumPointValues } from '../src/modules/overview/dashboard-format.ts'

test('user overview request encodes the local timezone and carries exact ledger decimals', async () => {
  const day = { date: '2026-12-19', text: 2, image: 0, video: 1, charged_points: '0.000001', refunded_points: '10.000000', net_points: '-9.999999' }
  const api = new ApiClient('user', async (path, init) => {
    const url = new URL(path, 'https://example.invalid')
    assert.equal(url.pathname, '/api/v1/me/overview')
    assert.equal(url.searchParams.get('days'), '30')
    assert.equal(url.searchParams.get('timezone'), 'Asia/Shanghai')
    assert.equal(init.headers.Authorization, 'Bearer user-session')
    return Response.json({ days: [day] })
  }, '', undefined)
  api.setToken('user-session')
  assert.deepEqual(await api.userOverview(30, 'Asia/Shanghai'), { days: [day] })
})

test('daily charts stack task types and place refunds below zero without changing precision', () => {
  const days = [
    { date: '2026-12-18', text: 2, image: 1, video: 3, net_points: '90071992547409.123450' },
    { date: '2026-12-19', text: 0, image: 0, video: 0, net_points: '-10.125000' },
  ]
  const points = trendPlot(days, 'points')
  assert.ok(points.y(points.values[0]) < points.baseline)
  assert.ok(points.y(points.values[1]) > points.baseline)
  assert.deepEqual(points.ticks.map(tick => tick.label), ['90071992547409.123450', '0', '-10.125000'])
  const tasks = trendPlot(days, 'tasks')
  assert.equal(tasks.values[0], 6)
  assert.deepEqual(tasks.bars.map(bar => bar.key), ['text', 'image', 'video'])
  assert.equal(trendPlot([{ ...days[1], net_points: '0.000000' }], 'points').baseline, 96)
  assert.equal(inProgressCount({ reserved: 1, queued: 2, running: 3, settlement_pending: 1, submit_unknown: 4, succeeded: 8 }), 7)
})

test('dashboard filters, detail pagination and alerts stay on the authenticated user routes', async () => {
  const seen = []
  const api = new ApiClient('user', async (path, init) => {
    seen.push(new URL(path, 'https://example.invalid'))
    assert.equal(init.method, 'GET')
    assert.equal(init.headers.Authorization, 'Bearer user-session')
    return Response.json({ items: [], next_cursor: 'next' })
  })
  api.setToken('user-session')
  await api.usageDashboard('24h', 'example-key')
  await api.usageDetails({ kind: 'points', start: '2026-12-18T16:00:00Z', end: '2026-12-19T16:00:00Z', model_id: 'example/model', key_id: 'example-key' }, 'next+/')
  await api.usageAlerts()
  assert.deepEqual(seen.map(url => url.pathname), ['/api/v1/me/usage-dashboard', '/api/v1/me/usage-dashboard/details', '/api/v1/me/usage-dashboard/alerts'])
  assert.deepEqual(Object.fromEntries(seen[0].searchParams), { window: '24h', key_id: 'example-key' })
  assert.equal(seen[1].searchParams.get('model_id'), 'example/model')
  assert.equal(seen[1].searchParams.get('cursor'), 'next+/')
})

test('aggregate overview and its chart details send no Key filter', async () => {
  const queries = []
  const api = new ApiClient('user', async path => {
    queries.push(Object.fromEntries(new URL(path, 'https://example.invalid').searchParams))
    return Response.json({ items: [] })
  }, '', undefined)
  api.setToken('user-session')
  const signal = new AbortController().signal
  const start = '2026-12-18T16:00:00Z', end = '2026-12-19T16:00:00Z'
  const model_filter = 'c'.repeat(64)
  await api.usageDashboard('7d', undefined, signal)
  await api.usageDetails({ kind: 'calls', start, end })
  await api.usageDetails({ kind: 'points', start, end, model_filter })
  assert.deepEqual(queries, [{ window: '7d' }, { kind: 'calls', start, end }, { kind: 'points', start, end, model_filter }])
})

test('dashboard arithmetic preserves precision, skips unavailable comparison and formats Shanghai buckets', () => {
  assert.equal(periodChange(125, 100), '+25%')
  assert.equal(periodChange(100, 128), '−21.88%')
  assert.equal(periodChange(125, 1), '+12400%')
  assert.equal(periodChange('80000.000000', '100000'), '−20%')
  assert.equal(periodChange(10, 0), null)
  assert.equal(periodChange('-1.000000', '1.000000'), null)
  assert.equal(periodChange(null, 1), null)
  assert.equal(sumPointValues(['90071992547409.123456', '-90071992547409.123455']), '0.000001')
  assert.equal(dashboardBucketLabel('2026-12-18T16:00:00Z', '24h', 'Asia/Shanghai'), '00:00')
})
