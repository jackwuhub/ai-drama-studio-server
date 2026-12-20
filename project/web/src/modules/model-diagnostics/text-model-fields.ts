import type { ModelCapability } from '../../api/model-templates'

// Native API requests may carry images inside the protocol payload; the
// platform editor and test form no longer expose a separate text upload slot.
export function withoutTextImageFields(capability: ModelCapability): ModelCapability {
  if (!capability.id.startsWith('text_')) return capability
  return {
    ...capability,
    inputs: (capability.inputs ?? []).filter(input => input.name !== 'images'),
    field_order: capability.field_order?.filter(name => name !== 'images'),
    rules: (capability.rules ?? []).filter(rule => !rule.fields.includes('images')),
  }
}
