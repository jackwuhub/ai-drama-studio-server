import type { Consumption } from '../../api/types'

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
  if (['image', 'image_generation', 'image_edit'].includes(row.type)) {
    const images = row.media_usage?.images
    return images != null && images > 0 ? `${images.toLocaleString('en-US')} 张` : missing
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
