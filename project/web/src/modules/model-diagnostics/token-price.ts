import type { PricingRule } from '../../api/types'

const cacheRateFields = [
  'per_1000000_cache_read', 'per_1000000_cache_write',
  'per_1000_cache_read', 'per_1000_cache_write',
] as const

export const isCacheRateField = (field: string) => cacheRateFields.some(key => key === field)

// An omitted rate and an explicit zero are different operator choices.
export function omitBlankCacheRates(rule: PricingRule): PricingRule {
  if (rule.unit !== 'token') return rule
  const result = { ...rule }
  for (const field of cacheRateFields) if (result[field] === '') delete result[field]
  return result
}
