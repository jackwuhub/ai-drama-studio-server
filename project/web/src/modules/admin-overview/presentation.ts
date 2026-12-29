import type { AdminOverviewDay, AdminOverviewHistory, AdminOverviewRuntime, AdminOverviewWorkerKind } from '../../api/types'
import { formatBusinessNumber, formatBusinessPercent } from '../../shared/business-number.ts'
import { toBusinessWallTime } from '../../shared/business-time.ts'
export const queueStages = [
  { key: 'flow_submitting', label: '请求处理中' },
  { key: 'flow_running', label: '已受理' },
  { key: 'flow_submit_unknown', label: '待确认' },
  { key: 'flow_settling', label: '结算中' },
] as const

export function validCount(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

export function count(value: unknown) {
  return formatBusinessNumber(validCount(value) ? value : null)
}

export function workerExecutionCounts(worker: AdminOverviewRuntime['worker']) {
  const definitions: { kind: AdminOverviewWorkerKind; label: string }[] = [
    { kind: 'processing', label: '处理任务' },
    { kind: 'billing', label: '计费任务' },
    { kind: 'processing_failed', label: '任务失败处理' },
    { kind: 'billing_failed', label: '计费失败处理' },
  ]
  return definitions.map(({ kind, label }) => {
    const pool = worker?.workers?.find(item => item.kind === kind)
    const available = worker && (worker.state === 'idle' || worker.state === 'busy')
      && pool && validCount(pool.active) && validCount(pool.capacity) && pool.capacity > 0 && pool.active <= pool.capacity
    return { kind, label, value: available ? pool.active : undefined, capacity: available ? pool.capacity : undefined,
      percent: available ? pool.active / pool.capacity * 100 : undefined }
  })
}

export function decimal(value?: string | null) {
  return formatBusinessNumber(value)
}

export function percentValue(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 && value <= 100
}

export function percent(value?: number | null) {
  return percentValue(value) ? formatBusinessPercent(value) : '—'
}

const latencyFormat = new Intl.NumberFormat('en-US', { useGrouping: false, maximumFractionDigits: 2 })

export function pressureLatency(value?: number | null) {
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return '—'
  if (value >= 60_000) return `${formatBusinessNumber(latencyFormat.format(value / 60_000))} min`
  if (value >= 1000) return `${latencyFormat.format(value / 1000)} s`
  return `${latencyFormat.format(value)} ms`
}

export function ratioPercent(ratio?: number | null) {
  if (typeof ratio !== 'number' || !percentValue(ratio * 100)) return '—'
  // Shift the original decimal instead of displaying binary multiplication residue.
  const [fraction, exponent = '0'] = String(ratio).split('e')
  return formatBusinessPercent(`${fraction}e${Number(exponent) + 2}`)
}

export const pressureTimeoutRate = ratioPercent

const capacityFormat = new Intl.NumberFormat('en-US', { useGrouping: false, maximumFractionDigits: 2 })

export function gib(bytes?: number | null) {
  return validCount(bytes) ? `${capacityFormat.format(bytes / 2 ** 30)} GiB` : '—'
}

export function totalCalls(trend?: AdminOverviewDay[]) {
  if (!trend?.length || !trend.every(day => validCount(day.calls))) return undefined
  const total = trend.reduce((sum, day) => sum + day.calls, 0)
  return validCount(total) ? total : undefined
}

export function generationSuccessRate(trend: AdminOverviewDay[]) {
  if (!trend.every(day => validCount(day.succeeded) && validCount(day.failed))) return undefined
  const succeeded = trend.reduce((sum, day) => sum + day.succeeded, 0)
  const completed = trend.reduce((sum, day) => sum + day.succeeded + day.failed, 0)
  return validCount(completed) && completed > 0 ? succeeded / completed * 100 : undefined
}

export function taskSuccessRate(succeeded?: number, failed?: number) {
  if (!validCount(succeeded) || !validCount(failed)) return undefined
  const completed = succeeded + failed
  return validCount(completed) && completed > 0 ? succeeded / completed * 100 : undefined
}

export function availableHistory(data?: AdminOverviewHistory | null) {
  const stats = data?.stats
  return stats?.generated_at && Number.isFinite(Date.parse(stats.generated_at)) ? stats : null
}

export function lastCoveredDay(value?: string | null) {
  const cutoff = Date.parse(value ?? '')
  // The source interval excludes its cutoff, including a cutoff exactly at midnight.
  return toBusinessWallTime(cutoff - 1).slice(0, 10)
}
