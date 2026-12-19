<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { EChartsCoreOption, EChartsType } from 'echarts/core'

const props = withDefaults(defineProps<{ option: EChartsCoreOption; label: string; height?: number }>(), { height: 268 })
const element = ref<HTMLElement | null>(null)
const phase = ref<'loading' | 'ready' | 'error'>('loading')
let chart: EChartsType | undefined
let observer: ResizeObserver | undefined
let themeObserver: MutationObserver | undefined
let unmounted = false

// Canvas cannot resolve CSS variables in option strings. Read the active
// palette once per theme/option change and leave series data untouched.
function themedOption(node: HTMLElement, option: EChartsCoreOption): EChartsCoreOption {
  const css = getComputedStyle(node)
  const token = (name: string) => css.getPropertyValue(`--pro-${name}`).trim()
  const resolveColor = <T>(color: T): T | string => {
    const variable = typeof color === 'string' && /^var\(--pro-([\w-]+)\)$/.exec(color)
    return variable ? token(variable[1]) : color
  }
  const text = token('text'), muted = token('muted'), line = token('line')
  const axis = (value: Record<string, any>): Record<string, any> => ({
    ...value, nameTextStyle: { ...value.nameTextStyle, color: muted },
    axisLabel: { ...value.axisLabel, color: muted },
    axisLine: { ...value.axisLine, lineStyle: { ...value.axisLine?.lineStyle, color: line } },
    splitLine: { ...value.splitLine, lineStyle: { ...value.splitLine?.lineStyle, color: line } },
  })
  const map = (value: any, transform: typeof axis) => Array.isArray(value) ? value.map(transform) : value && transform(value)
  return {
    ...option, textStyle: { ...option.textStyle, color: text },
    color: Array.isArray(option.color) ? option.color.map(resolveColor) : option.color,
    xAxis: map(option.xAxis, axis), yAxis: map(option.yAxis, axis),
    legend: map(option.legend, value => ({ ...value, textStyle: { ...value.textStyle, color: muted }, pageTextStyle: { ...value.pageTextStyle, color: muted }, pageIconColor: muted, pageIconInactiveColor: line })),
    tooltip: map(option.tooltip, value => ({ ...value, backgroundColor: token('surface'), borderColor: line, textStyle: { ...value.textStyle, color: text } })),
    series: map(option.series, value => ({
      ...value,
      ...(value.type === 'pie' ? { itemStyle: { ...value.itemStyle, borderColor: token('surface') } } : {}),
      ...(Array.isArray(value.data) ? {
        data: value.data.map(item => item?.itemStyle?.color ? { ...item, itemStyle: { ...item.itemStyle, color: resolveColor(item.itemStyle.color) } } : item),
      } : {}),
    })),
  }
}
function updateOption() {
  if (chart && element.value) chart.setOption(themedOption(element.value, props.option), { notMerge: true })
}

onMounted(async () => {
  try {
    const { init } = await import('./echarts')
    const node = element.value
    if (unmounted || !node) return
    const layout = () => {
      if (unmounted || !node.clientWidth || !node.clientHeight) return
      if (chart) {
        chart.resize()
      } else {
        try {
          chart = init(node)
          updateOption()
          phase.value = 'ready'
        } catch {
          chart?.dispose()
          chart = undefined
          phase.value = 'error'
        }
      }
    }
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(layout)
      observer.observe(node)
    } else {
      window.addEventListener('resize', layout)
      removeResizeListener = () => window.removeEventListener('resize', layout)
    }
    if (typeof MutationObserver !== 'undefined') {
      themeObserver = new MutationObserver(updateOption)
      themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
    }
    layout()
  } catch {
    if (!unmounted) phase.value = 'error'
  }
})

let removeResizeListener: (() => void) | undefined
watch(() => props.option, updateOption)
onBeforeUnmount(() => {
  unmounted = true
  observer?.disconnect()
  themeObserver?.disconnect()
  removeResizeListener?.()
  chart?.dispose()
})
</script>

<template>
  <div class="chart-frame" :style="{ height: `${height}px` }" :aria-busy="phase === 'loading'">
    <div ref="element" class="chart-surface" role="img" :aria-label="label" />
    <p v-if="phase !== 'ready'" role="status" class="chart-message">
      {{ phase === 'loading' ? '正在加载图表…' : '图表加载失败，请查看明细。' }}
    </p>
  </div>
</template>

<style scoped>
.chart-frame { position: relative; min-width: 0; }
.chart-surface { width: 100%; height: 100%; }
.chart-message { position: absolute; inset: 0; display: grid; place-content: center; margin: 0; color: var(--pro-muted); pointer-events: none; }
</style>
