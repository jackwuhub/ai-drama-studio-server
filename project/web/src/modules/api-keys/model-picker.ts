import type { Model } from '../../api/types'

export const keyModelLimit = 100
export const keyModelCategories = [
  { value: 'all', label: '全部' },
  { value: 'text', label: '文字' },
  { value: 'image', label: '图片' },
  { value: 'video', label: '视频' },
] as const

export type KeyModelCategory = (typeof keyModelCategories)[number]['value']
export type KeyCatalogModel = Model & { offering_id: string }

export function keyModelCategory(model: Model): Exclude<KeyModelCategory, 'all'> | 'other' {
  switch (model.capability) {
    case 'text': return 'text'
    case 'image_generation':
    case 'image_edit': return 'image'
    case 'video_generation': return 'video'
    default: return 'other'
  }
}

export function keyModelFallback(model: Model) {
  switch (model.capability) {
    case 'text': return '文本生成'
    case 'image_generation': return '文生图'
    case 'image_edit': return '图生图'
    case 'video_generation': return '视频生成'
    default: return '能力未标注'
  }
}

export function keyModelPublicId(model: Model) { return model.public_model_id || model.id || '' }
export function keyModelName(model: Model) { return model.name || keyModelPublicId(model) || '未命名模型' }

export function matchesKeyModel(model: Model, search: string) {
  const term = search.trim().toLowerCase()
  return !term || [keyModelName(model), keyModelPublicId(model), model.offering_id ?? ''].some(text => text.toLowerCase().includes(term))
}

export function keyModelSelection(models: readonly Model[], selectedIds: readonly string[], category: KeyModelCategory, search: string) {
  const byId = new Map<string, KeyCatalogModel>()
  for (const model of models) {
    if (model.offering_id && !byId.has(model.offering_id)) byId.set(model.offering_id, { ...model, offering_id: model.offering_id })
  }
  const selected = [...new Set(selectedIds)].flatMap(id => byId.get(id) ?? [])
  const selectedSet = new Set(selectedIds)
  const available = [...byId.values()].filter(model => !selectedSet.has(model.offering_id))
  const visible = available.filter(model => (category === 'all' || keyModelCategory(model) === category) && matchesKeyModel(model, search))
  return { selected, available, visible }
}
