import type { AdminOverview, AdminOverviewDay, AdminOverviewQueue } from '../../api/types'
import { formatBusinessNumber, formatBusinessPercent } from '../../shared/business-number.ts'
import { toBusinessWallTime } from '../../shared/business-time.ts'

export const queueStages = [
  { key: 'reserved', label: '已预占' },
  { key: 'submitting', label: '提交中' },
  { key: 'queued', label: '排队中' },
  { key: 'running', label: '处理中' },
  { key: 'submit_unknown', label: '提交待确认' },
  { key: 'settlement_pending', label: '待结算' },
] as const satisfies readonly { key: keyof AdminOverviewQueue; label: string }[]

export function validCount(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

export function count(value: unknown) {
  return formatBusinessNumber(validCount(value) ? value : null)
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

export function pressureLatency(value?: number | null) {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
    ? `${formatBusinessNumber(value)} ms` : '—'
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

export function availableHistory(data?: AdminOverview | null) {
  const stats = data?.stats
  return stats?.generated_at && Number.isFinite(Date.parse(stats.generated_at)) ? stats : null
}

export function lastCoveredDay(value?: string | null) {
  const cutoff = Date.parse(value ?? '')
  // The source interval excludes its cutoff, including a cutoff exactly at midnight.
  return toBusinessWallTime(cutoff - 1).slice(0, 10)
}

export function activeTasks(queue?: AdminOverviewQueue | null) {
  if (!queue || !queueStages.every(({ key }) => validCount(queue[key]))) return undefined
  const total = queueStages.reduce((sum, { key }) => sum + queue[key], 0)
  return validCount(total) ? total : undefined
}
