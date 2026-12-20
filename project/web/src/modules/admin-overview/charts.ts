import type { EChartsCoreOption } from 'echarts/core'
import type { AdminOverviewDay, AdminOverviewModel, AdminOverviewQueue, AdminOverviewRankMetric } from '../../api/types'
import { lastCoveredDay, percentValue, queueStages, validCount } from './presentation.ts'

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

const colors = [2, 1, 4, 9, 6, 8, 3, 5, 10, 7].map(index => `var(--pro-data-${index})`)
export const rankColor = (index: number) => colors[index % colors.length]
const base: EChartsCoreOption = { animation: false, color: colors }
// Rich text tooltips don't inject model names or other server strings as HTML.
const tooltip = { trigger: 'axis', renderMode: 'richText', confine: true, axisPointer: { type: 'shadow' } }
const valueAxis = { type: 'value' }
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

type Series = { name: string; values: (number | null)[]; kind?: 'bar' | 'line'; axis?: 0 | 1; stack?: string }
function daily(dates: string[], series: Series[], yAxis: unknown = countAxis): EChartsCoreOption | null {
  if (!series.some(item => item.values.some(value => value !== null))) return null
  return {
    ...base, tooltip, legend, yAxis,
    grid: { top: 57, left: 58, right: Array.isArray(yAxis) ? 62 : 24, bottom: 28 },
    xAxis: { ...categoryAxis, data: dates, axisLabel: { ...categoryAxis.axisLabel, formatter: (date: string) => date.slice(5) } },
    series: series.map(({ name, values, kind = 'line', axis = 0, stack }) => ({
      name, type: kind, yAxisIndex: axis, data: values,
      ...(kind === 'line' ? { connectNulls: false, symbolSize: dates.length <= 7 ? 6 : 4 } : { barMaxWidth: 36, stack }),
    })),
  }
}

type Covered = (date: string) => boolean
const coordinates = (days: AdminOverviewDay[], covered: Covered, read: (day: AdminOverviewDay) => number | null) =>
  days.map(day => covered(day.date) ? read(day) : null)

export function generationStatusTrend(days: AdminOverviewDay[], generatedAt?: string | null): EChartsCoreOption | null {
  const cutoff = lastCoveredDay(generatedAt)
  const recent = days.slice(-7)
  const metrics = [
    ['succeeded', '已完成'], ['failed', '失败'], ['submit_unknown', '提交待确认'], ['settlement_pending', '待结算'],
  ] as const
  return daily(recent.map(day => day.date), metrics.map(([key, name]) => ({
    name, values: coordinates(recent, date => !!cutoff && date <= cutoff, day => int(day[key])),
  })))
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
    { name: '每日去重用户', kind: 'bar', values: coordinates(days, covered, day => int(day.active_users)) },
  ], { ...countAxis, name: '人' })
  const keys = capabilityKeys(days, covered)
  return daily(dates, [
    ...keys.map(key => ({ name: `${capabilityName(key)}调用`, kind: 'bar' as const, stack: 'calls_by_type', values: coordinates(days, covered, day => capabilityCount(day, key)) })),
    { name: '全部调用', kind: keys.length ? 'line' : 'bar', values: coordinates(days, covered, day => int(day.calls)) },
  ], { ...countAxis, name: '次' })
}

export function pointsChart(days: AdminOverviewDay[], covered: Covered) {
  return daily(days.map(day => day.date), [
    { name: '实扣', kind: 'bar', values: coordinates(days, covered, day => decimalCoordinate(day.charged_points)) },
    { name: '退款', kind: 'bar', values: coordinates(days, covered, day => decimalCoordinate(day.refunded_points)) },
    { name: '净额', values: coordinates(days, covered, day => decimalCoordinate(day.net_points)) },
  ], { ...valueAxis, name: '积分' })
}

export function dollarsChart(days: AdminOverviewDay[], covered: Covered) {
  return daily(days.map(day => day.date), [
    { name: '积分折值', kind: 'bar', values: coordinates(days, covered, day => decimalCoordinate(day.matched_points_usd)) },
    { name: '上游净成本', kind: 'bar', values: coordinates(days, covered, day => decimalCoordinate(day.matched_upstream_usd)) },
    { name: '利润', values: coordinates(days, covered, day => decimalCoordinate(day.verified_difference_usd)) },
    { name: '覆盖率', axis: 1, values: coordinates(days, covered, day => coveragePercent(day.coverage_ratio)) },
  ], [{ ...valueAxis, name: '元' }, { type: 'value', name: '覆盖率', min: 0, max: 100, splitLine: { show: false }, axisLabel: { formatter: '{value}%' } }])
}

export function rankChart(models: AdminOverviewModel[], metric: AdminOverviewRankMetric): EChartsCoreOption | null {
  const data = models.map(model => metric === 'net_points' ? decimalCoordinate(model.net_points) : int(model[metric]))
  if (!data.some(value => value !== null)) return null
  const label = (model: AdminOverviewModel, index: number) => `${index + 1}. ${model.model_name || model.model_id}${model.capability ? ` · ${capabilityName(model.capability)}` : ''}`
  // A ring represents shares of positive values only. Refunded net totals can
  // be negative; show those on a signed scale instead of inventing a share.
  if (!data.some(value => value !== null && value < 0)) {
    const slices = models.flatMap((model, index) => (data[index] ?? 0) > 0 ? [{ name: label(model, index), value: data[index], itemStyle: { color: rankColor(index) } }] : [])
    if (!slices.length) return null
    return {
      ...base,
      tooltip: { trigger: 'item', renderMode: 'richText', confine: true, formatter: '{b}\n{c}（{d}%）' },
      series: [{ name: rankMetrics.find(item => item.key === metric)?.label, type: 'pie', radius: ['51%', '81%'], center: ['50%', '51%'],
        label: { show: false }, labelLine: { show: false }, itemStyle: { borderWidth: 2 }, data: slices }],
    }
  }
  return {
    ...base, tooltip,
    grid: { top: 12, left: 28, right: 24, bottom: 28 },
    xAxis: metric === 'net_points' ? valueAxis : countAxis,
    yAxis: { ...categoryAxis, inverse: true, data: models.map(label), axisLabel: { formatter: (_: string, index: number) => `${index + 1}` }, axisTick: { show: false }, axisLine: { onZero: false } },
    series: [{ name: rankMetrics.find(item => item.key === metric)?.label, type: 'bar', data: data.map((value, index) => ({ value, itemStyle: { color: rankColor(index) } })), barMaxWidth: 20 }],
  }
}


export function businessQueueChart(queue?: AdminOverviewQueue | null): EChartsCoreOption | null {
  if (!queue) return null
  const data = queueStages.map(({ key }) => int(queue[key]))
  if (!data.some(value => value !== null)) return null
  return {
    ...base, tooltip,
    grid: { top: 5, left: 77, right: 20, bottom: 5 },
    xAxis: { ...countAxis, show: false },
    yAxis: { ...categoryAxis, inverse: true, data: queueStages.map(stage => stage.label), axisTick: { show: false } },
    series: [{ name: '业务任务数', type: 'bar', barMaxWidth: 15, data: data.map((value, index) => ({ value, itemStyle: { color: index > 3 ? colors[2] : colors[0] } })) }],
  }
}
