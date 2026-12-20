import type { UpstreamCatalogModel, UpstreamModelType, UpstreamOffering } from '../../api/types'

export type PickerCatalogModel = UpstreamCatalogModel & { type: UpstreamModelType }
type PickerRow = { model_id: string; catalog?: PickerCatalogModel; offering?: UpstreamOffering }

// Exact observed AICost mislabels. This affects the picker only, never dispatch.
const imageMislabels = new Set([
  'gemini-3-pro-image-preview', 'gemini-3.1-flash-image-preview',
  'gemini-nano-banana-2.1', 'gemini-nano-banana-3', 'gemini-nano-banana-3-8k',
  'gpt-image-2-4k', 'gpt-image-2.5-flare-4k', 'gpt-image-2.5-sunburst-4k',
  'gpt-image-2.6-flare', 'gpt-image-2.6-flare-4k', 'gpt-image-2.6-flare-max',
  'gpt-image-2.6-sunburst', 'gpt-image-2.6-sunburst-4k', 'gpt-image-2.6-sunburst-max',
  'gpt-image-mj', 'seedream-5.5',
])

export function hasSavedModelConfiguration(offering: UpstreamOffering) {
  return (offering.current_configuration_revision ?? offering.configuration_version ?? 0) > 0
}

export function isPendingModel(offering: UpstreamOffering) {
  if (offering.status === 'unpublished') return offering.previously_published === true || hasSavedModelConfiguration(offering)
  return offering.status === 'draft' && hasSavedModelConfiguration(offering)
}

export function pickerModelType(row: PickerRow): UpstreamModelType {
  if (row.catalog?.type === 'image' || row.catalog?.type === 'video') return row.catalog.type
  const id = row.model_id.toLowerCase()
  if (imageMislabels.has(id)) return 'image'
  if (id === 'kl-magi-2-1080p-2') return 'video'
  if (row.catalog?.type === 'text') return 'text'
  switch (row.offering?.capability) {
    case 'text': return 'text'
    case 'image_generation':
    case 'image_edit': return 'image'
    case 'video_generation': return 'video'
    default: return 'other'
  }
}

export function pickerCatalogCapabilityMatches(row: PickerRow) {
  const capability = row.catalog?.capability
  const type = capability === 'image_generation' || capability === 'image_edit' ? 'image'
    : capability === 'video_generation' ? 'video' : capability === 'text' ? 'text' : 'other'
  return type !== 'other' && type === pickerModelType(row)
}

export function filterPickerModels(rows: PickerRow[], category: 'all' | UpstreamModelType, search: string) {
  const term = search.trim().toLowerCase()
  return rows.filter(row => (category === 'all' || pickerModelType(row) === category)
    && [row.model_id, row.offering?.public_model_id, row.offering?.display_name].some(value => value?.toLowerCase().includes(term)))
}

export function unlistedModels(choices: PickerCatalogModel[], offerings: UpstreamOffering[] | null, scope?: string, primary = false) {
  if (offerings == null || !scope) return []
  const models = new Map<string, PickerRow>()
  for (const item of choices) models.set(item.model_id, { model_id: item.model_id, catalog: item })
  const excluded = new Set<string>()
  for (const item of offerings) {
    if (item.credential_scope !== scope && !(primary && !item.credential_scope && item.public_model_id === item.model_id)) continue
    if (item.status === 'retired') continue
    if (item.status === 'published') { excluded.add(item.model_id); continue }
    if (isPendingModel(item)) { excluded.add(item.model_id); continue }
    models.set(item.model_id, { ...models.get(item.model_id), model_id: item.model_id, offering: item })
  }
  return [...models.values()].filter(row => !excluded.has(row.model_id))
}
