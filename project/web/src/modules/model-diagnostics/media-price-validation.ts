import type { PricingRule } from '../../api/types'

const decimal = /^(0|[1-9][0-9]*)(\.[0-9]{1,6})?$/

export function positiveMediaRate(value?: string): boolean {
  return !!value && decimal.test(value) && /[1-9]/.test(value)
}

// Additive dimensions can each be zero. At least one configured component
// must be positive; the server checks the selected total for each request.
export function hasPositiveMediaPrice(rule: PricingRule): boolean {
  const base = rule.unit === 'second' ? rule.per_second : rule.unit === 'image' ? rule.per_image : rule.per_request
  if (positiveMediaRate(base)) return true
  return rule.additive_prices?.dimensions.some(d => positiveMediaRate(d.rate) ||
    Object.values(d.rates ?? {}).some(positiveMediaRate)) ?? false
}
