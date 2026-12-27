import type { UpstreamCatalogModel, UpstreamModelType, UpstreamOffering } from '../../api/types'

export type PickerCatalogModel = UpstreamCatalogModel & { type: UpstreamModelType }
export type PickerRow = { model_id: string; catalog?: PickerCatalogModel; offering?: UpstreamOffering; candidateType?: UpstreamModelType }

export const pickerRequestInterfaces = [
  { value: 'openai_chat', type: 'text', label: 'Chat Completions · /v1/chat/completions' },
  { value: 'openai_responses', type: 'text', label: 'Responses · /v1/responses' },
  { value: 'anthropic_messages', type: 'text', label: 'Claude Messages · /v1/messages' },
  { value: 'gemini_generate_content', type: 'text', label: 'Gemini 文本 · /v1beta/models/{model}:generateContent' },
  { value: 'openai_images', type: 'image', label: '图片生成 · /v1/images/generations' },
  { value: 'openai_image_edit', type: 'image', label: '图片编辑 · /v1/images/edits' },
  { value: 'openai_videos', type: 'video', label: '视频 · /v1/videos' },
] as const

export function pickerRequestInterface(value: unknown) {
  return pickerRequestInterfaces.find(item => item.value === value)
}

export function pickerCategoryProtocol(category: UpstreamModelType) {
  switch (category) {
    case 'text': return 'openai_chat'
    case 'image': return 'openai_images'
    case 'video': return 'openai_videos'
    default: return undefined
  }
}

export function hasSavedModelConfiguration(offering: UpstreamOffering) {
  return (offering.current_configuration_revision ?? offering.configuration_version ?? 0) > 0
}

export function isPendingModel(offering: UpstreamOffering) {
  if (offering.status === 'unpublished') return offering.previously_published === true || hasSavedModelConfiguration(offering)
  return offering.status === 'draft' && hasSavedModelConfiguration(offering)
}

export function pickerModelType(row: PickerRow): UpstreamModelType {
  const offering = row.offering
  if (!offering) return 'other'
  if ('request_protocol' in offering && offering.request_protocol) return pickerRequestInterface(offering.request_protocol)?.type ?? 'other'
  if (!offering.api?.length) return 'other'
  // A persisted API may share a wire protocol across capabilities. Use the
  // offering's capability with that saved evidence, never catalog metadata.
  switch (offering.capability) {
    case 'text': return 'text'
    case 'image_generation':
    case 'image_edit': return 'image'
    case 'video_generation': return 'video'
    default: return 'other'
  }
}

export function filterPickerModels(rows: PickerRow[], category: 'all' | UpstreamModelType, search: string, modelType = pickerModelType) {
  const term = search.trim().toLowerCase()
  return rows.filter(row => (category === 'all' || modelType(row) === category)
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
    if (item.status !== 'draft' && item.status !== 'unpublished') continue
    models.set(item.model_id, { ...models.get(item.model_id), model_id: item.model_id, offering: item })
  }
  return [...models.values()].filter(row => !excluded.has(row.model_id))
}
