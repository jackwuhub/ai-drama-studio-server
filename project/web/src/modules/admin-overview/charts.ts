import type { EChartsCoreOption } from 'echarts/core'
import type { AdminOverviewAiPressure, AdminOverviewDay, AdminOverviewModel, AdminOverviewQueue, AdminOverviewRankMetric } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import { toBusinessWallTime } from '../../shared/business-time.ts'
import { businessQueueStages, percent, percentValue, ratioPercent, validCount } from './presentation.ts'

export const rankMetrics = [
  { key: 'calls', label: '调用量', unit: '次' },
  { key: 'failed', label: '失败数', unit: '项' },
  { key: 'net_points', label: '净消耗积分', unit: '积分' },
] as const

export const capabilityNames: Record<string, string> = {
  text: '文本', image: '图片', image_generation: '图片生成', image_edit: '图片编辑',
  video: '视频', video_generation: '视频生成', audio: '音频',
}
export const capabilityName = (key: string) => Object.hasOwn(capabilityNames, key) ? capabilityNames[key] : key

const chartColor = (name: string) => `var(--pro-chart-${name})`
const cyan = chartColor('cyan'), blue = chartColor('blue'), violet = chartColor('violet'), amber = chartColor('amber')
const colors = [cyan, violet, amber, blue, ...[5, 2, 6, 8, 10, 9].map(index => `var(--pro-data-${index})`)]
const rankTone = (index: number) => colors[index % colors.length]
const capabilityTones = colors.filter(tone => tone !== blue)
const depth = new Map([[cyan, chartColor('cyan-depth')], [blue, chartColor('blue-depth')], [violet, chartColor('violet-depth')], [amber, chartColor('amber-depth')]])
const gradient = (from: string, to: string, x2: number, y2: number) => ({
  type: 'linear' as const, x: 0, y: 0, x2, y2,
  colorStops: [{ offset: 0, color: from }, { offset: 1, color: to }],
})
const coloredFill = (tone: string, x2: number, y2: number) => gradient(tone, depth.get(tone) ?? chartColor('blue-depth'), x2, y2)
export const rankSwatch = (index: number) => `linear-gradient(135deg, ${rankTone(index)}, ${depth.get(rankTone(index)) ?? chartColor('blue-depth')})`
const base: EChartsCoreOption = { animation: true, animationDuration: 0, animationDurationUpdate: 350, animationEasingUpdate: 'cubicOut', color: colors }
// Rich text tooltips don't inject model names or other server strings as HTML.
const tooltip = { trigger: 'axis', renderMode: 'richText', confine: true, axisPointer: { type: 'shadow', shadowStyle: { color: chartColor('hover') } }, valueFormatter: formatBusinessNumber }
const valueAxis = { type: 'value', axisLabel: { formatter: formatBusinessNumber }, splitLine: { lineStyle: { type: 'dashed', color: chartColor('grid') } } }
const countAxis = { ...valueAxis, minInterval: 1, min: 0 }
const categoryAxis = { type: 'category', axisLabel: { hideOverlap: true }, axisTick: { alignWithLabel: true } }
const legend = { type: 'scroll', top: 4, left: 4, right: 4 }
const int = (value: unknown) => validCount(value) ? value : null
export function decimalCoordinate(value?: string | null) {
  if (typeof value !== 'string' || !/^-?\d+(?:\.\d+)?$/.test(value)) return null
  const number = Number(value)
  return Number.isFinite(number) ? number : null
}
export function coveragePercent(ratio?: number | null) {
  return typeof ratio === 'number' && percentValue(ratio * 100) ? ratio * 100 : null
}

type Series = { id?: string; name: string; values: (number | null)[]; kind?: 'bar' | 'line'; axis?: 0 | 1; stack?: string; display?: (index: number) => string; tone: string; fill?: boolean }
const linePaint = (tone: string) => ({
  lineStyle: { color: tone, width: 2, shadowColor: chartColor('halo'), shadowBlur: 6 },
  itemStyle: { color: tone },
})
const areaPaint = { color: gradient(chartColor('wash'), chartColor('clear'), 0, 1) }
function daily(dates: string[], series: Series[], yAxis: unknown = countAxis): EChartsCoreOption | null {
  if (!series.some(item => item.values.some(value => value !== null))) return null
  return {
    ...base, tooltip, legend, yAxis,
    grid: { top: 57, left: 58, right: Array.isArray(yAxis) ? 62 : 24, bottom: 28 },
    xAxis: { ...categoryAxis, data: dates, axisLabel: { ...categoryAxis.axisLabel, formatter: (date: string) => date.slice(5) } },
    series: series.map(({ name, id = name, values, kind = 'line', axis = 0, stack, display, tone, fill }) => ({
      id: `${id}:${kind}`, name, type: kind, yAxisIndex: axis, data: values, color: tone,
      ...(display ? { tooltip: { valueFormatter: (_value: unknown, index: number) => display(index) } } : {}),
      ...(kind === 'line'
        ? { ...linePaint(tone), connectNulls: false, symbolSize: dates.length <= 7 ? 6 : 4, ...(fill ? { areaStyle: areaPaint } : {}) }
        : { barMaxWidth: 36, stack, itemStyle: { color: coloredFill(tone, 0, 1), borderRadius: stack ? 0 : 3 } }),
    })),
  }
}

type Covered = (date: string) => boolean
const coordinates = (days: AdminOverviewDay[], covered: Covered, read: (day: AdminOverviewDay) => number | null) =>
  days.map(day => covered(day.date) ? read(day) : null)

function decimalSeries(days: AdminOverviewDay[], covered: Covered, name: string, read: (day: AdminOverviewDay) => string | null | undefined, tone: string, kind?: 'bar'): Series {
  const values = coordinates(days, covered, day => decimalCoordinate(read(day)))
  // Coordinates still use Number; only the tooltip reads the source decimal.
  return { name, kind, tone, values, display: index => formatBusinessNumber(values[index] == null ? null : read(days[index])) }
}

export function capabilityKeys(days: AdminOverviewDay[], covered: Covered) {
  const keys = new Set(days.filter(day => covered(day.date)).flatMap(day => Object.keys(day.calls_by_type ?? {})))
  return [
    ...Object.keys(capabilityNames).filter(key => keys.has(key)),
    ...Array.from(keys).filter(key => !Object.hasOwn(capabilityNames, key)).sort(),
  ]
}

export function capabilityCount(day: AdminOverviewDay, key: string) {
  const counts = day.calls_by_type
  if (!counts || typeof counts !== 'object' || Array.isArray(counts)) return null
  // A missing key within a returned map is explicitly zero; a missing map is unknown.
  return Object.hasOwn(counts, key) ? int(counts[key]) : 0
}

export function activityChart(days: AdminOverviewDay[], covered: Covered, view: 'calls' | 'users') {
  const dates = days.map(day => day.date)
  if (view === 'users') return daily(dates, [
    { name: '每日去重用户', kind: 'bar', tone: blue, values: coordinates(days, covered, day => int(day.active_users)) },
  ], { ...countAxis, name: '人' })
  const keys = capabilityKeys(days, covered)
  return daily(dates, [
    ...keys.map((key, index) => ({ id: `capability:${key}`, name: `${capabilityName(key)}调用`, kind: 'bar' as const, tone: capabilityTones[index % capabilityTones.length], stack: 'calls_by_type', values: coordinates(days, covered, day => capabilityCount(day, key)) })),
    { name: '全部调用', kind: keys.length ? 'line' : 'bar', tone: blue, fill: true, values: coordinates(days, covered, day => int(day.calls)) },
  ], { ...countAxis, name: '次' })
}

export function pointsChart(days: AdminOverviewDay[], covered: Covered) {
  return daily(days.map(day => day.date), [
    decimalSeries(days, covered, '实扣', day => day.charged_points, cyan, 'bar'),
    decimalSeries(days, covered, '退款', day => day.refunded_points, violet, 'bar'),
    decimalSeries(days, covered, '净额', day => day.net_points, amber),
  ], { ...valueAxis, name: '积分' })
}

export function dollarsChart(days: AdminOverviewDay[], covered: Covered) {
  const coverage = coordinates(days, covered, day => coveragePercent(day.coverage_ratio))
  return daily(days.map(day => day.date), [
    decimalSeries(days, covered, '积分折值', day => day.matched_points_usd, cyan, 'bar'),
    decimalSeries(days, covered, '上游净成本', day => day.matched_upstream_usd, violet, 'bar'),
    decimalSeries(days, covered, '利润', day => day.verified_difference_usd, amber),
    { name: '覆盖率', tone: blue, axis: 1, values: coverage, display: index => ratioPercent(coverage[index] == null ? null : days[index].coverage_ratio) },
  ], [{ ...valueAxis, name: '元' }, { ...valueAxis, name: '覆盖率', min: 0, max: 100, splitLine: { show: false }, axisLabel: { formatter: percent } }])
}

export function rankChart(models: AdminOverviewModel[], metric: AdminOverviewRankMetric): EChartsCoreOption | null {
  const data = models.map(model => metric === 'net_points' ? decimalCoordinate(model.net_points) : int(model[metric]))
  if (!data.some(value => value !== null)) return null
  const label = (model: AdminOverviewModel, index: number) => `${formatBusinessNumber(index + 1)}. ${model.model_name || model.model_id || '未命名模型'}${model.capability ? ` · ${capabilityName(model.capability)}` : ''}`
  const display = (index: number) => formatBusinessNumber(data[index] == null ? null : metric === 'net_points' ? models[index].net_points : data[index])
  // A ring represents shares of positive values only. Refunded net totals can
  // be negative; show those on a signed scale instead of inventing a share.
  if (!data.some(value => value !== null && value < 0)) {
    const sliceIndexes = models.flatMap((_, index) => (data[index] ?? 0) > 0 ? [index] : [])
    if (!sliceIndexes.length) return null
    const slices = sliceIndexes.map(index => ({ id: JSON.stringify([models[index].model_id, models[index].capability]), name: label(models[index], index), value: data[index], itemStyle: { color: coloredFill(rankTone(index), 1, 1) } }))
    const total = slices.reduce((sum, slice) => sum + (slice.value ?? 0), 0)
    return {
      ...base,
      tooltip: { trigger: 'item', renderMode: 'richText', confine: true,
        formatter: ({ name, dataIndex }: { name: string; dataIndex: number }) => {
          const share = percent((slices[dataIndex]?.value ?? 0) / total * 100)
          return `${name} · ${display(sliceIndexes[dataIndex])}（${share}）`
        } },
      series: [{ id: `rank:${metric}:pie`, name: rankMetrics.find(item => item.key === metric)?.label, type: 'pie', radius: ['56%', '82%'], center: ['50%', '51%'],
        label: { show: false }, labelLine: { show: false }, itemStyle: { borderWidth: .5, shadowColor: chartColor('halo'), shadowBlur: 10 },
        emphasis: { scaleSize: 3 }, data: slices }],
    }
  }
  return {
    ...base, tooltip,
    grid: { top: 12, left: 28, right: 24, bottom: 28 },
    xAxis: metric === 'net_points' ? valueAxis : countAxis,
    yAxis: { ...categoryAxis, inverse: true, data: models.map(label), axisLabel: { formatter: (_: string, index: number) => formatBusinessNumber(index + 1) }, axisTick: { show: false }, axisLine: { onZero: false } },
    series: [{ id: `rank:${metric}:bar`, name: rankMetrics.find(item => item.key === metric)?.label, type: 'bar', tooltip: { valueFormatter: (_value: unknown, index: number) => display(index) }, data: data.map((value, index) => ({ id: JSON.stringify([models[index].model_id, models[index].capability]), value, itemStyle: { color: coloredFill(rankTone(index), 1, 0), borderRadius: 3 } })), barMaxWidth: 20 }],
  }
}


export function businessQueueChart(queue?: AdminOverviewQueue | null): EChartsCoreOption | null {
  if (!queue) return null
  const stages = businessQueueStages(queue)
  const data = stages.map(({ key }) => int(queue[key]))
  if (!data.some(value => value !== null)) return null
  return {
    ...base,
    tooltip: { ...tooltip, axisPointer: { ...tooltip.axisPointer, axis: 'y' } },
    grid: { top: 5, left: stages.length > 4 ? 66 : 56, right: 16, bottom: 5 },
    xAxis: { ...countAxis, show: false, max: data.every(value => value == null || value === 0) ? 1 : null },
    yAxis: { ...categoryAxis, inverse: true, data: stages.map(stage => stage.label), axisTick: { show: false } },
    series: [{ id: 'business-queue', name: '业务任务数', type: 'bar', barMaxWidth: 12, showBackground: false,
      label: { show: false },
      data: data.map((value, index) => ({ value, itemStyle: { color: coloredFill(stages[index].key === 'flow_submit_unknown' ? amber : cyan, 1, 0), borderRadius: 3 } })) }],
  }
}

export function aiPressureChart(pressure?: AdminOverviewAiPressure | null): EChartsCoreOption | null {
  if (!pressure) return null
  const end = Date.parse(pressure.sampled_at)
  if (!Number.isFinite(end)) return null
  const start = end - 5 * 60_000
  const series = ([['下游请求', blue, pressure.downstream], ['上游请求', violet, pressure.upstream]] as const).flatMap(([name, tone, sample]) => {
    if (!Array.isArray(sample?.trend)) return []
    const data = sample.trend.flatMap(point => {
      const sampled = point && typeof point.time === 'string' ? Date.parse(point.time) : NaN
      return sampled >= start && sampled <= end ? [[sampled, int(point.requests)] as const] : []
    }).sort(([a], [b]) => a - b)
    return data.some(([, value]) => value !== null) ? [{ id: name, name, type: 'bar', itemStyle: { color: tone }, barMaxWidth: 8,
      data: data.map(value => ({ id: String(value[0]), value })) }] : []
  })
  if (!series.length) return null
  const clock = (value: number) => toBusinessWallTime(value).slice(11, 19)
  return {
    ...base,
    tooltip: { ...tooltip, axisPointer: { type: 'line', lineStyle: { color: chartColor('grid') }, label: { formatter: ({ value }: { value: number }) => clock(value) } },
      formatter: (points: { seriesName: string; value: readonly [number, number | null] }[]) => points.length ? [clock(points[0].value[0]), ...points.map(point => `${point.seriesName} ${formatBusinessNumber(point.value[1])} 次`)].join('\n') : '' },
    legend: { top: 0, left: 0 },
    grid: { top: 28, left: 34, right: 10, bottom: 25 },
    xAxis: { type: 'time', min: start, max: end, splitNumber: 3, axisLabel: { hideOverlap: true, formatter: clock } },
    yAxis: countAxis,
    series,
  }
}
