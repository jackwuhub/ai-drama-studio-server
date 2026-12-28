import type { Consumption } from '../../api/types'

export function mediaParameterRows(row: Consumption): { label: string; value: string }[] {
  const p = row.media_parameters
  if (!p || row.type === 'text') return []
  const items: { label: string; value: string }[] = []
  if (p.size) items.push({ label: '尺寸', value: p.size.replace('x', ' × ') })
  if (p.resolution) items.push({ label: '分辨率', value: p.resolution })
  if (p.aspect_ratio) items.push({ label: '比例', value: p.aspect_ratio })
  if ((row.type === 'video' || row.type === 'video_generation') && p.seconds && p.seconds > 0) {
    items.push({ label: '时长', value: `${p.seconds} 秒` })
  }
  return items
}

export function requestMode(row: Consumption, missing = '—'): string {
  if (row.request_mode) return row.request_mode
  if (row.type === 'text' && row.stream != null) return row.stream ? '流式' : '非流式'
  if (row.type === 'video' || row.type === 'video_generation') return '异步'
  return missing
}

export function usageSummary(row: Consumption, missing = '—'): string {
  if (row.type === 'text') {
    const count = (n: number | null | undefined) => n == null ? missing : n.toLocaleString('en-US')
    if (row.input_tokens == null && row.output_tokens == null) return missing
    return `${count(row.input_tokens)} / ${count(row.output_tokens)} Token`
  }
  if (['image', 'image_generation', 'image_edit', 'video', 'video_generation'].includes(row.type) && row.media_parameters) {
    const parts = mediaParameterRows(row).map(item => item.value)
    if (parts.length) return parts.join(' · ')
  }
  if (['image', 'image_generation', 'image_edit'].includes(row.type)) {
    return missing
  }
  if (row.type === 'video' || row.type === 'video_generation') {
    const media = row.media_usage
    const seconds = media?.billable_seconds ?? media?.video_seconds
    const parts: string[] = []
    if (seconds != null && seconds > 0) parts.push(`${seconds.toLocaleString('en-US')} 秒`)
    if (media?.resolution) parts.push(media.resolution)
    return parts.length ? parts.join(' · ') : missing
  }
  return missing
}
