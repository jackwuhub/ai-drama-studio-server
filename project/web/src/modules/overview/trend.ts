import type { UserOverviewDay } from '../../api/types'

export const taskSeries = [
  { key: 'text', label: '文本', color: 'var(--pro-data-1)' },
  { key: 'image', label: '图片', color: 'var(--pro-data-3)' },
  { key: 'video', label: '视频', color: 'var(--pro-data-2)' },
] as const

export const sumCounts = (counts: Record<string, number>) => Object.values(counts).reduce((sum, count) => sum + count, 0)

/** Use numbers only for geometry. The exact strings remain the source of labels. */
export function trendPlot(days: UserOverviewDay[], kind: 'tasks' | 'points') {
  const values = days.map(day => kind === 'tasks' ? day.text + day.image + day.video : Number(day.net_points))
  const top = Math.max(0, ...values)
  const bottom = Math.min(0, ...values)
  const span = top - bottom || 1
  const step = 100 / Math.max(1, days.length)
  const x = (i: number) => (i + 0.5) * step
  const y = (value: number) => 4 + ((top || (bottom === 0 ? 1 : 0)) - value) / span * 92
  const describe = (value: number) => kind === 'tasks' ? String(value) : days[values.indexOf(value)]?.net_points ?? '0'
  const ticks = [
    ...(top > 0 ? [{ position: y(top), label: describe(top) }] : []),
    { position: y(0), label: '0' },
    ...(bottom < 0 ? [{ position: y(bottom), label: describe(bottom) }] : []),
  ]
  const bars = kind === 'tasks' ? days.flatMap((day, index) => {
    let sum = 0
    return taskSeries.flatMap(({ color, key }) => {
      const count = day[key]
      if (!count) return []
      sum += count
      return [{ index, key, color, left: x(index) - step * .32, top: y(sum), width: step * .64, height: y(sum - count) - y(sum) }]
    })
  }) : []
  return { bars, values, x, y, ticks, baseline: y(0), line: values.map((value, i) => `${x(i)},${y(value)}`).join(' ') }
}
