import type { PricingRule } from '../../api/types.ts'
import { displayPriceRate, priceFieldLabels, priceFields } from './pricing.ts'

// Keep exact decimals in an audit comparison (no rounding or 万 abbreviation).
export function effectivePriceNoticeRows(before: PricingRule, after: PricingRule, beforeActualOnly = false, afterActualOnly = false) {
  const fields = new Set([...(beforeActualOnly ? [] : priceFields[before.unit]), ...(afterActualOnly ? [] : priceFields[after.unit])])
  return [...fields].map(field => ({
    field, label: priceFieldLabels[field],
    before: beforeActualOnly ? undefined : displayPriceRate(field, before[field]),
    after: afterActualOnly ? undefined : displayPriceRate(field, after[field]),
  })).filter(row => row.before !== undefined || row.after !== undefined)
}
