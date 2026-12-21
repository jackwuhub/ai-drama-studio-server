import { formatBusinessNumber } from './business-number.ts'

export const formatPoints = formatBusinessNumber

/** Canonical decimal text for the outgoing form; never abbreviate a payload. */
export function canonicalPoints(value: string): string {
  return value.replace(/^(-?\d+)\.(\d+)$/, (_, whole: string, fraction: string) => {
    const significant = fraction.replace(/0+$/, '')
    return significant ? `${whole}.${significant}` : /^-0+$/.test(whole) ? '0' : whole
  })
}
