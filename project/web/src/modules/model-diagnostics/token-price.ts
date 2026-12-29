import type { PricingRule } from '../../api/types'

// All token prices are per million tokens. Empty prices are zero.
export function normalizeTokenPrices(rule: PricingRule): PricingRule {
  if (rule.unit !== 'token') return rule
  return {
    unit: 'token',
    per_1000000_uncached_input: rule.per_1000000_uncached_input || rule.per_1000000_input || '0',
    per_1000000_output: rule.per_1000000_output || '0',
    per_1000000_cache_read: rule.per_1000000_cache_read || '0',
    per_1000000_cache_write: rule.per_1000000_cache_write || '0',
  }
}
