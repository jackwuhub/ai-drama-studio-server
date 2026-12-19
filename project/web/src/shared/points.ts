/** Trim only insignificant decimal zeros; never convert displayed credits to Number. */
export function formatPoints(value: string | null | undefined): string {
  return (value ?? '—').replace(/^(-?\d+)\.(\d+)$/, (_, whole: string, fraction: string) => {
    const significant = fraction.replace(/0+$/, '')
    return significant ? `${whole}.${significant}` : /^-0+$/.test(whole) ? '0' : whole
  })
}
