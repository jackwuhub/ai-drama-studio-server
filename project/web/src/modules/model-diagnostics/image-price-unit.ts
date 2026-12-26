import type { CapabilityField, CapabilityTemplate } from '../../api/model-templates'
import type { PricingRule } from '../../api/types'

// Older image configurations may explicitly allow multiple outputs.
export function isImageBatchField(field: CapabilityField): boolean {
  return field.name === 'count' && ((field.maximum ?? 1) > 1 || Number(field.default ?? 1) > 1 ||
    !!field.allowed_values?.some(value => value > 1) || !!field.options?.some(value => Number(value) > 1))
}
export function hasImageBatch(template?: CapabilityTemplate): boolean {
  return !!template?.capabilities.some(capability => capability.id.startsWith('image_') &&
    capability.parameters.some(isImageBatchField))
}

export function imagePricePerRequest(rule: PricingRule, multiple: boolean): PricingRule {
  if (rule.unit !== 'image' || multiple) return rule
  const { per_image, additive_prices, ...rest } = rule
  return { ...rest, unit: 'request', per_request: per_image,
    ...(additive_prices ? { additive_prices: { dimensions: additive_prices.dimensions.map(dimension =>
      dimension.unit === 'image' ? { ...dimension, unit: 'request' } : dimension) } } : {}) }
}
