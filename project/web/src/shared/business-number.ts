export type BusinessNumber = string | number | bigint | null | undefined

/** Presentation only. Round decimal strings without converting them to binary floats. */
export function formatBusinessNumber(value: BusinessNumber): string {
  return formatDecimal(value, false)
}

/** Accept a value already expressed in percentage points, not a 0–1 ratio. */
export function formatBusinessPercent(value: BusinessNumber): string {
  const number = formatDecimal(value, true)
  return number === '—' ? number : `${number}%`
}

/** Computed price previews only: hide floating-point residue without changing quoted or stored values. */
export function formatPriceEstimate(value: number | null | undefined): string {
  if (typeof value === 'number' && Number.isFinite(value) && value !== 0 && Math.abs(value) < 5e-13) {
    const [mantissa, exponent] = value.toExponential(5).split('e')
    return `${mantissa!.replace(/0+$/, '').replace(/\.$/, '')}e${exponent}`
  }
  return formatDecimal(value, false, 12)
}

function formatDecimal(value: BusinessNumber, percent: boolean, smallDecimals?: number): string {
  if (value == null || typeof value === 'number' && !Number.isFinite(value)) return '—'
  const text = String(value).trim()
  if (text.length > 4096) return '—'
  const match = /^([+-]?)(\d+)(?:\.(\d*))?(?:e([+-]?\d+))?$/i.exec(text)
  if (!match) return '—'
  const [, sign, integer = '', fraction = '', exponentText = '0'] = match
  const exponent = Number(exponentText)
  if (!Number.isInteger(exponent) || Math.abs(exponent) > 4096) return '—'
  const digits = integer + fraction
  const significant = digits.replace(/^0+/, '')
  if (!significant) return '0'
  const point = integer.length + exponent - (digits.length - significant.length)
  const prefix = sign === '-' ? '-' : ''
  const display = (n: string, places: number) => {
    const whole = places <= 0 ? '0' : n.slice(0, places).padEnd(places, '0')
    const decimal = (places < 0 ? '0'.repeat(-places) + n : n.slice(places)).replace(/0+$/, '')
    return prefix + whole + (decimal ? `.${decimal}` : '')
  }
  if (!percent && point < 3 && smallDecimals === undefined) return display(significant, point)

  // Round halves away from zero using the decimal digits.
  const wan = !percent && point >= 5
  const decimals = !percent && point < 3 ? smallDecimals ?? 2 : 2
  const precisionPoint = point - (wan ? 4 : 0) + decimals
  if (precisionPoint < 0) return '0'
  const unrounded = significant.slice(0, precisionPoint).padEnd(precisionPoint, '0')
  const rounded = (BigInt(unrounded) + ((significant[precisionPoint] ?? '0') >= '5' ? 1n : 0n)).toString().padStart(decimals + 1, '0')
  if (/^0+$/.test(rounded)) return '0'
  if (!percent && !wan && rounded === '1000000') return `${prefix}1万`
  return display(rounded, rounded.length - decimals) + (wan ? '万' : '')
}
