import { chartRankTones } from '../../shared/chart-palette.ts'

export interface ModelCallSeries {
  model: string
  label?: string
  count: number
}

export interface KeyTrendPoint {
  bucket: string
  label?: string
  count: number | null
  previousCount?: number | null
}

export interface ModelNetSeries {
  model: string
  label?: string
  charge: string
  refund: string
  net: string
}

export interface ModelNetBucket {
  bucket: string
  label?: string
  incomplete?: boolean
  models: readonly ModelNetSeries[]
}

export type UsageBucketSelection =
  | { bucket: string; source: 'key-trend'; keyId?: string; model?: never }
  | { bucket: string; source: 'model-net'; model?: string; keyId?: never }

const colors = chartRankTones
export const otherColor = 'var(--pro-data-other)'
export const otherModel = '__other__'

function modelOrder(a: string, b: string) {
  return a < b ? -1 : a > b ? 1 : 0
}

export function modelCallDonut(models: readonly ModelCallSeries[]) {
  const sorted = models.filter(item => Number.isFinite(item.count) && item.count > 0)
    .sort((a, b) => b.count - a.count || modelOrder(a.model, b.model))
  const total = sorted.reduce((sum, item) => sum + item.count, 0)
  const ranked = sorted.filter(item => item.model !== otherModel)
  const top = ranked.slice(0, 5)
  const members = ranked.slice(5)
  const aggregate = sorted.filter(item => item.model === otherModel)
  const otherCount = [...members, ...aggregate].reduce((sum, item) => sum + item.count, 0)
  const slices = [
    ...top.map(item => ({ ...item, members: [item] })),
    ...(otherCount ? [{ model: otherModel, label: aggregate[0]?.label ?? '其他模型', count: otherCount, members }] : []),
  ]
  let start = 0
  return { total, top, slices: slices.map((slice, i) => {
    const length = i === slices.length - 1 ? 100 - start : slice.count / total * 100
    const result = { ...slice, start, length }
    start += length
    return result
  }) }
}

/** A real arc gives SVG hit testing the visible wedge instead of a full dashed circle. */
export function donutArc(start: number, length: number) {
  const point = (position: number) => {
    const angle = (position / 100 - .25) * 2 * Math.PI
    return `${50 + Math.cos(angle) * 40},${50 + Math.sin(angle) * 40}`
  }
  // Two half arcs keep the command shape and flags stable as slices cross
  // 50% or cover the whole ring, so the SVG path can interpolate.
  return `M${point(start)}A40,40 0 0 1 ${point(start + length / 2)}A40,40 0 0 1 ${point(start + length)}`
}

export const motionPath = (path: string) => `path("${path}")`

/** Use the same model color in the two charts, with top-five models having distinct colors. */
export function usageModelColors(top: readonly ModelCallSeries[], buckets: readonly ModelNetBucket[]) {
  const ids = [...new Set([...top.map(item => item.model), ...buckets.flatMap(bucket => bucket.models.map(item => item.model)).sort(modelOrder)])].filter(id => id !== otherModel)
  const byModel = new Map(ids.map((id, i) => [id, colors[i % colors.length]]))
  return (model: string) => byModel.get(model) ?? otherColor
}

export function bucketSlots(length: number) {
  const step = 100 / Math.max(length, 1)
  return { step, x: (index: number) => (index + .5) * step }
}

export function bucketTicks(length: number) {
  if (length <= 0) return []
  if (length <= 3) return Array.from({ length }, (_, i) => i)
  return [0, Math.floor((length - 1) / 2), length - 1]
}

export function keyCountTrend(data: readonly KeyTrendPoint[], compare: boolean, sharedTop = 0) {
  const { x } = bucketSlots(data.length)
  const validCount = (value: number | null | undefined): value is number => typeof value === 'number' && Number.isFinite(value) && value >= 0
  const current = data.map(point => point.count)
  const previous = compare ? data.map(point => point.previousCount) : []
  const top = Math.max(sharedTop, ...[...current, ...previous].filter(validCount))
  const y = (count: number) => 94 - (top ? count / top : 0) * 86
  function series(values: readonly (number | null | undefined)[]) {
    const paths: string[] = []
    const pathKeys: string[] = []
    const dots: { x: number; y: number; index: number }[] = []
    let path = ''
    let buckets: string[] = []
    function closePath() {
      if (!path) return
      paths.push(path)
      pathKeys.push(JSON.stringify(buckets))
      path = ''
      buckets = []
    }
    values.forEach((value, index) => {
      if (!validCount(value)) {
        closePath()
        return
      }
      const point = { x: x(index), y: y(value), index }
      dots.push(point)
      buckets.push(data[index].bucket)
      path += `${path ? ' L' : 'M'}${point.x},${point.y}`
    })
    closePath()
    return { paths, pathKeys, dots }
  }
  const ticks = [...(top ? [{ position: y(top), label: String(top) }] : []), { position: y(0), label: '0' }]
  return { current: series(current), previous: series(previous), ticks, x }
}

function parseDecimal(value: string) {
  const match = /^(-?)(\d+)(?:\.(\d+))?$/.exec(value)
  return match ? { negative: match[1] === '-', whole: match[2], fraction: match[3] ?? '' } : null
}

/** Scale net decimals together so mixed-sign stacks and their axis labels remain exact. */
export function modelNetStack(buckets: readonly ModelNetBucket[]) {
  const { step, x } = bucketSlots(buckets.length)
  const parsed = buckets.map(bucket => bucket.models.map(model => parseDecimal(model.net)))
  const precision = parsed.reduce((max, bucket) => bucket.reduce((inner, value) => Math.max(inner, value?.fraction.length ?? 0), max), 0)
  const scaled = (value: ReturnType<typeof parseDecimal>) => value === null ? 0n
    : BigInt(`${value.negative ? '-' : ''}${value.whole}${value.fraction.padEnd(precision, '0')}`)
  function decimal(value: bigint): string {
    const digits = (value < 0n ? -value : value).toString().padStart(precision + 1, '0')
    const abs = precision ? `${digits.slice(0, -precision)}.${digits.slice(-precision).replace(/0+$/, '')}`.replace(/\.$/, '') : digits
    return value < 0n ? `-${abs}` : abs
  }
  let top = 0n
  let bottom = 0n
  const stacks = buckets.flatMap((bucket, index) => {
    let positive = 0n
    let negative = 0n
    return bucket.models.flatMap((model, modelIndex) => {
      const net = scaled(parsed[index][modelIndex])
      if (net === 0n) return []
      const from = net > 0n ? positive : negative
      const to = from + net
      if (net > 0n) {
        positive = to
        if (positive > top) top = positive
      } else {
        negative = to
        if (negative < bottom) bottom = negative
      }
      return [{ model, index, lower: net > 0n ? from : to, upper: net > 0n ? to : from }]
    })
  })
  // Quantize the ratio at a subpixel scale instead of converting large exact values to floats.
  const span = top - bottom
  const y = (value: bigint) => span ? 8 + Number((top - value) * 8_600_000n / span) / 100_000 : 94
  const bars = stacks.map(({ model, index, lower, upper }) => ({
    ...model, index, left: x(index) - step * .31, width: step * .62,
    top: y(upper), height: y(lower) - y(upper),
  }))
  const ticks = [
    ...(top > 0n ? [{ position: y(top), label: decimal(top) }] : []),
    { position: y(0n), label: '0' },
    ...(bottom < 0n ? [{ position: y(bottom), label: decimal(bottom) }] : []),
  ]
  return { bars, baseline: y(0n), ticks, x }
}
