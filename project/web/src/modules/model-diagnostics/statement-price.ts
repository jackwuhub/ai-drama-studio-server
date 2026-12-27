// The percentage applies to the verified statement, independently of platform rates.
export function validXiaoxiaoMarkup(value: string): boolean {
  const match = /^(0|[1-9]\d{0,4})(?:\.(\d{1,6}))?$/.exec(value)
  if (!match) return false
  return BigInt(match[1] + (match[2] ?? '').padEnd(6, '0')) <= 10_000_000_000n
}

// Match the server's decimal percentage calculation without binary floats.
// Two-rate token tariffs require an exact result at 14 decimal places.
export function markedPrice(value: string | undefined, markup: string, precision = 6): string | undefined {
  if (!value || !/^(0|[1-9]\d{0,13})(?:\.\d{1,14})?$/.test(value) || !validXiaoxiaoMarkup(markup)) return
  const [whole, fraction = ''] = value.split('.')
  const [percentWhole, percentFraction = ''] = markup.split('.')
  const scale = 10n ** BigInt(precision)
  const numerator = BigInt(whole + fraction) * (100000000n + BigInt(percentWhole + percentFraction.padEnd(6, '0'))) * scale
  const denominator = 10n ** BigInt(fraction.length) * 100000000n
  if (precision === 14 && numerator % denominator !== 0n) return
  const units = numerator / denominator
  const integer = units / scale
  const decimal = (units % scale).toString().padStart(precision, '0').replace(/0+$/, '')
  return decimal ? `${integer}.${decimal}` : integer.toString()
}
