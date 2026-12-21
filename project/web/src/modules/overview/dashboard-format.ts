import { formatBusinessPercent } from '../../shared/business-number.ts'

export function dashboardBucketLabel(start: string, window: '24h' | '7d', timezone: string): string {
  return new Intl.DateTimeFormat('zh-CN', {
    timeZone: timezone, ...(window === '24h' ? { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' } : { month: 'numeric', day: 'numeric' }),
  }).format(new Date(start))
}

export function dashboardTimestamp(value: string, timezone: string): string {
  return new Intl.DateTimeFormat('zh-CN', { timeZone: timezone, month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(new Date(value))
}

function microUnits(value: string | number): bigint | null {
  const [whole, fraction = ''] = String(value).split('.')
  if (!/^-?\d+$/.test(whole) || !/^\d{0,6}$/.test(fraction)) return null
  const base = BigInt(whole.replace(/^-/, '') + fraction.padEnd(6, '0'))
  return whole.startsWith('-') ? -base : base
}

export function sumPointValues(values: string[]): string {
  const total = values.reduce((sum, value) => sum + (microUnits(value) ?? 0n), 0n)
  const absolute = total < 0n ? -total : total
  return `${total < 0n ? '-' : ''}${absolute / 1_000_000n}.${String(absolute % 1_000_000n).padStart(6, '0')}`
}

export function periodChange(current: string | number | null | undefined, previous: string | number | null | undefined): string | null {
  if (current == null || previous == null) return null
  const a = microUnits(current), b = microUnits(previous)
  // Avoid percentages on zero/negative net spend or when refunds flip the sign.
  if (a === null || b === null || b <= 0n || a < 0n) return null
  const diff = a - b
  const percent = Number((diff < 0n ? -diff : diff) * 100n) / Number(b)
  if (!Number.isFinite(percent)) return null
  const label = formatBusinessPercent(percent)
  return `${label === '0%' ? '' : diff > 0n ? '+' : '−'}${label}`
}
