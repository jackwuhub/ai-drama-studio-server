import { useId } from 'vue'
import { chartBlue, chartRankTones, chartViolet, chartCyan, chartAmber } from '../../shared/chart-palette.ts'
export { chartSwatch } from '../../shared/chart-palette.ts'

export const trendTones = [...new Set([chartBlue, chartViolet, chartCyan, chartAmber, ...chartRankTones])]
export const chartTones = [...new Set([...chartRankTones, ...Array.from({ length: 8 }, (_, i) => `var(--pro-data-${i + 1})`), 'var(--pro-data-other)'])]
export type ChartPaintKind = 'fill' | 'bar' | 'area'

export function useChartPaint() {
  const prefix = `usage-${useId()}`
  const id = (tone: string, kind: ChartPaintKind) => `${prefix}-${kind}-${chartTones.indexOf(tone)}`
  const paint = (tone: string, kind: ChartPaintKind = 'fill') => `url(#${id(tone, kind)})`
  return { id, paint }
}

// Close each contiguous line segment against the zero baseline.
export function areaPath(path: string) {
  const points = [...path.matchAll(/[ML]([\d.]+),([\d.]+)/g)]
  if (!points.length) return ''
  return `${path} L${points.at(-1)![1]},94 L${points[0][1]},94 Z`
}

export function moveChartIndex(event: KeyboardEvent, index: number, length: number, update: (index: number) => void) {
  const next = event.key === 'ArrowLeft' ? index - 1 : event.key === 'ArrowRight' ? index + 1
    : event.key === 'Home' ? 0 : event.key === 'End' ? length - 1 : null
  if (next === null || !length) return
  event.preventDefault()
  update(Math.max(0, Math.min(length - 1, next)))
}
