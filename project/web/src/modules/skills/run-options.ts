import type { SkillCatalog, SkillRun } from '../../api/types'

export function skillOptionIndex(catalog?: SkillCatalog | null) {
  return new Map(catalog?.categories.flatMap(category => category.items.map(item => [item.id, item] as const)))
}

export function recordedSkillOptions(run: Pick<SkillRun, 'option_ids'>, index: ReturnType<typeof skillOptionIndex>) {
  return [...new Set(run.option_ids ?? [])].map(id => ({ id, label: index.get(id)?.label || id, preview: index.get(id)?.preview_url }))
}
