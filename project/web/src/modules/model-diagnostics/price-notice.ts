import type { PricingRule } from '../../api/types.ts'
import { displayPriceRate, priceFieldLabels, priceFields } from './pricing.ts'

// Keep exact decimals in an audit comparison (no rounding or 万 abbreviation).
export function effectivePriceNoticeRows(before: PricingRule, after: PricingRule) {
  const fields = new Set([...priceFields[before.unit], ...priceFields[after.unit]])
  return [...fields].map(field => ({
    field, label: priceFieldLabels[field],
    before: displayPriceRate(field, before[field]),
    after: displayPriceRate(field, after[field]),
  })).filter(row => row.before !== undefined || row.after !== undefined)
}
