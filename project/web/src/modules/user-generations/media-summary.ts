import type { Generation } from '../../api/types'

/** A short request summary. Full settings remain available in task details. */
export function mediaSummary(task: Pick<Generation, 'type' | 'media_summary'>): string {
  const s = task.media_summary
  if (!s || task.type === 'text') return '—'
  const parts: string[] = []
  if (task.type === 'image') {
    if (s.requested_image_size) parts.push(s.requested_image_size.replace('x', ' × '))
    if (s.requested_aspect_ratio) parts.push(s.requested_aspect_ratio)
    if (s.requested_image_count) parts.push(`${s.requested_image_count} 张`)
  } else {
    if (s.requested_resolution) parts.push(s.requested_resolution.replace('x', ' × '))
    if (s.requested_aspect_ratio) parts.push(s.requested_aspect_ratio)
    if (s.requested_seconds) parts.push(`${s.requested_seconds} 秒`)
  }
  return parts.join(' · ') || '—'
}
