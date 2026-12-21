import type { UsageDashboard, UsageDetailFilter, UsageDetailItem, UsageMetrics, UsageWindow } from './types'

const hour = 3_600_000
const day = 24 * hour
const models = [
  { model_id: 'demo-text', model_name: '示例文字模型', other: false, model_filter: '1'.repeat(64) },
  { model_id: 'demo-image', model_name: '示例图片模型', other: false, model_filter: '2'.repeat(64) },
  { model_id: 'demo-video', model_name: '示例视频模型', other: false, model_filter: '3'.repeat(64) },
]
type FixtureKey = UsageDashboard['key_options'][number]
type FixtureEvent = { at: number; model: number; key: FixtureKey; calls: number; charge: number; refund: number }
function demoEvents(keys: FixtureKey[], now: number): FixtureEvent[] {
  if (!keys.length) return []
  const firstHour = Math.floor(now / hour) * hour
  return Array.from({ length: 14 * 24 }, (_, i) => models.flatMap((_, model) => {
    const calls = (i * (model + 3) + Math.floor(i / 24) * (model + 1)) % (6 - model)
    const charge = calls * [125_000, 850_000, 2_500_000][model]
    const refund = i % 23 === model ? [400_000, 1_200_000, 4_000_000][model] : 0
    return calls || refund ? [{ at: firstHour - i * hour, model, key: keys[(i + model) % keys.length], calls, charge, refund }] : []
  })).flat()
}
const fixed = (micros: number) => (micros / 1e6).toFixed(6)
const measure = (events: FixtureEvent[]): UsageMetrics => {
  const charge = events.reduce((n, e) => n + e.charge, 0), refund = events.reduce((n, e) => n + e.refund, 0)
  return { calls: events.reduce((n, e) => n + e.calls, 0), charged_points: fixed(charge), refunded_points: fixed(refund), net_points: fixed(charge - refund) }
}

export function mockUsageReport(window: UsageWindow, keyID: string, keys: FixtureKey[], withExamples: boolean): UsageDashboard {
  const now = Date.now(), today = Math.floor((now + 8 * hour) / day) * day - 8 * hour
  const size = window === '24h' ? hour : day, count = window === '24h' ? 24 : 7
  const end = (window === '24h' ? Math.floor(now / hour) * hour : today) + size
  const events = (withExamples ? demoEvents(keys, now) : []).filter(e => !keyID || e.key.key_id === keyID)
  const iso = (value: number) => new Date(value).toISOString()
  function period(periodEnd: number): UsageDashboard['current'] {
    const start = periodEnd - count * size
    const periodEvents = events.filter(e => e.at >= start && e.at < periodEnd)
    const rows = models.map((model, i) => ({ model_id: model.model_id, model_name: model.model_name, metrics: measure(periodEvents.filter(e => e.model === i)) }))
    return {
      start: iso(start), end: iso(periodEnd), complete: true, totals: measure(periodEvents), api: measure(periodEvents), model_count: rows.filter(m => m.metrics.calls > 0).length,
      models: rows, keys: [],
      trend: Array.from({ length: count }, (_, i) => {
        const from = start + i * size
        const hits = periodEvents.filter(e => e.at >= from && e.at < from + size)
        return { start: iso(from), end: iso(from + size), source: from >= today ? 'live' : 'snapshot', metrics: measure(hits), api_calls: measure(hits).calls,
          key_calls: keys.map(({ key_id, alias }) => ({ key_id, alias, calls: measure(hits.filter(event => event.key.key_id === key_id)).calls })).filter(key => key.calls > 0),
          series: models.map((model, index) => ({ model_id: model.model_id, metrics: measure(hits.filter(e => e.model === index)) })) }
      }),
    }
  }
  return { timezone: 'Asia/Shanghai', window, as_of: iso(now), key_options: keys, series: models, current: period(end), previous: period(end - count * size) }
}

export function mockUsageDetails(filter: UsageDetailFilter, keys: FixtureKey[], withExamples: boolean, cursor: string) {
  const entries = (withExamples ? demoEvents(keys, Date.now()) : []).filter(e =>
    e.at >= Date.parse(filter.start) && e.at < Date.parse(filter.end) && (!filter.key_id || filter.key_id === e.key.key_id)
    && (!filter.model_id || filter.model_id === models[e.model].model_id)
    && (!filter.model_filter || filter.model_filter === models[e.model].model_filter))
  const items = entries.flatMap((e): UsageDetailItem[] => {
    const base = { kind: filter.kind, job_id: `usage-demo-${e.at}-${e.model}`, occurred_at: new Date(e.at).toISOString(), model_id: models[e.model].model_id, model: models[e.model].model_name, key_alias: e.key.alias,
      type: ['text', 'image', 'video'][e.model], status: 'succeeded' }
    if (filter.kind === 'calls') return Array.from({ length: e.calls }, (_, index) => ({ ...base, job_id: `${base.job_id}-${index}` }))
    const list: UsageDetailItem[] = []
    if (e.charge) list.push({ ...base, points: fixed(e.charge), entry_type: 'charge' })
    if (e.refund) list.push({ ...base, points: fixed(-e.refund), entry_type: 'refund' })
    return list
  })
  const start = Number(cursor) || 0
  return { items: items.slice(start, start + 20), next_cursor: items.length > start + 20 ? String(start + 20) : '' }
}
