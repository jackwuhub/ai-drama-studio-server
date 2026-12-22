import type { EChartsCoreOption } from 'echarts/core'

type Axis = { type?: string; data?: unknown; min?: unknown; max?: unknown }
type Series = { id?: string; name?: string; type?: string; data?: unknown }
const list = <T>(value: unknown): T[] => Array.isArray(value) ? value : value ? [value as T] : []

export function chartUpdateState(option: EChartsCoreOption) {
  const x = list<Axis>(option.xAxis), y = list<Axis>(option.yAxis)
  return {
    shape: JSON.stringify([
      x.map(axis => axis.type), y.map(axis => axis.type), list(option.grid).length,
      list(option.legend).length, list<{ trigger?: string }>(option.tooltip).map(item => item.trigger),
    ]),
    // Formatter functions change identity between polls even when figures do not.
    geometry: JSON.stringify([
      [...x, ...y].map(({ data, min, max }) => [data, min, max]),
      list<Series>(option.series).map(({ id, name, type, data }) => [id ?? name, type, data]),
    ]),
  }
}

export function planChartUpdate(option: EChartsCoreOption, previous: ReturnType<typeof chartUpdateState> | undefined, allowMotion: boolean) {
  const current = chartUpdateState(option)
  const reset = previous?.shape !== current.shape
  return {
    current,
    animation: !reset && previous?.geometry !== current.geometry && allowMotion && option.animation !== false,
    merge: reset ? { notMerge: true } : { replaceMerge: ['series'] },
  }
}
