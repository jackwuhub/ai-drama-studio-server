import type { AdminOverviewDay, AdminOverviewHistory, AdminOverviewQueue, AdminOverviewRuntime, AdminOverviewWorkerLaneKind } from '../../api/types'
import { formatBusinessNumber, formatBusinessPercent } from '../../shared/business-number.ts'
import { toBusinessWallTime } from '../../shared/business-time.ts'
import { generationStatusLabel } from '../generations/status.ts'

export const queueStages = [
  { key: 'flow_submitting', label: generationStatusLabel('submitting') },
  { key: 'flow_running', label: generationStatusLabel('running') },
  { key: 'flow_submit_unknown', label: '待确认' },
  { key: 'flow_settling', label: '结算中' },
] as const

export function businessQueueStages(queue?: AdminOverviewQueue | null) {
  return validCount(queue?.platform_queued) ? [{ key: 'platform_queued', label: '平台排队' } as const, ...queueStages] : queueStages
}

export function platformQueueWait(oldest?: string | null, sampledAt?: string) {
  if (!oldest || !sampledAt) return '—'
  const duration = Date.parse(sampledAt) - Date.parse(oldest)
  if (!Number.isFinite(duration) || duration < 0) return '—'
  const seconds = Math.floor(duration / 1000)
  if (seconds < 60) return `${seconds} 秒`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes} 分 ${seconds % 60} 秒`
  return `${Math.floor(minutes / 60)} 小时 ${minutes % 60} 分`
}

export function validCount(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

export function count(value: unknown) {
  return formatBusinessNumber(validCount(value) ? value : null)
}

export function workerExecutionCounts(worker: AdminOverviewRuntime['worker']) {
  const active = (kind: AdminOverviewWorkerLaneKind) => {
    const lane = worker?.lanes?.find(item => item.kind === kind)
    return lane && (lane.state === 'idle' || lane.state === 'busy') && validCount(lane.active) ? lane.active : undefined
  }
  const query = active('delivery_query'), deadline = active('delivery_deadline')
  return [
    { label: '生成派发', value: active('generation_dispatch') },
    { label: '交付处理', value: query !== undefined && deadline !== undefined ? query + deadline : undefined },
    { label: '常规结算', value: active('regular_settlement') },
    { label: '异常补查', value: active('ledger_audit') },
  ]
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
