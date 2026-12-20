export const BUSINESS_TIME_ZONE = 'Asia/Shanghai'
export const BUSINESS_TIME_LABEL = '北京时间（UTC+8）'
const offset = '+08:00'
const offsetMs = 8 * 60 * 60 * 1000
const wallTime = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2})?$/

/** Format an instant as a UTC+8 calendar value, independent of the device clock zone. */
export function toBusinessWallTime(value: string | number | Date | null | undefined): string {
  const instant = typeof value === 'number' ? value : value instanceof Date ? value.getTime() : value && /(?:Z|[+-]\d{2}:\d{2})$/.test(value) ? Date.parse(value) : NaN
  const shifted = new Date(instant + offsetMs)
  return Number.isFinite(shifted.getTime()) ? shifted.toISOString().slice(0, 19) : ''
}

export function formatBusinessTime(value?: string | number | Date | null): string {
  return toBusinessWallTime(value).replace('T', ' ') || '—'
}

/** Interpret a date-picker value as UTC+8, rejecting impossible calendar dates. */
export function parseBusinessWallTime(value: string): number {
  if (!wallTime.test(value)) return NaN
  const full = value.length === 16 ? `${value}:00` : value
  const instant = Date.parse(`${full}${offset}`)
  return toBusinessWallTime(instant) === full ? instant : NaN
}

export function businessFilterInstant(value: string): number {
  return /(?:Z|[+-]\d{2}:\d{2})$/.test(value) ? Date.parse(value) : parseBusinessWallTime(value)
}

export function businessFilterISO(value: string): string {
  const instant = businessFilterInstant(value)
  if (!Number.isFinite(instant)) throw new Error('日期时间无效，请重新选择（UTC+8）')
  return new Date(instant).toISOString()
}
