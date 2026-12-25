<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import { bucketSlots, bucketTicks, keyCountTrend, motionPath, type KeyTrendPoint } from './presentation'
import ChartPaintDefs from './ChartPaintDefs.vue'
import { areaPath, chartSwatch, moveChartIndex, trendTones, useChartPaint } from './chart-paint'

const props = defineProps<{ series: readonly { id: string; alias: string; points: readonly KeyTrendPoint[] }[]; compare?: boolean; rangeKey?: string }>()
const { id: paintId, paint } = useChartPaint()
const points = computed(() => props.series[0]?.points ?? [])
const selected = ref(0), hovered = ref<number | null>(null), activeKey = ref('')
watch(points, (next, old) => {
  const retained = next.findIndex(point => point.bucket === old?.[selected.value]?.bucket)
  selected.value = retained >= 0 ? retained : Math.max(0, next.length - 1)
  hovered.value = null
}, { immediate: true })
watch(() => props.series, series => { if (!series.some(key => key.id === activeKey.value)) activeKey.value = '' })
const index = computed(() => hovered.value ?? selected.value)
const point = computed(() => points.value[index.value])
const x = computed(() => bucketSlots(points.value.length).x(index.value))
const top = computed(() => props.series.reduce((best, key) => key.points.reduce((peak, p) => Math.max(peak, p.count ?? 0, props.compare ? p.previousCount ?? 0 : 0), best), 0))
const lines = computed(() => props.series.map((key, i) => ({ ...key, color: trendTones[i % trendTones.length], plot: keyCountTrend(key.points, !!props.compare, top.value) })))
const counts = computed(() => lines.value.map(key => ({ ...key, point: key.points[index.value] })))
const count = (n?: number | null) => n == null ? '—' : `${formatBusinessNumber(n)} 次`
const label = (p?: KeyTrendPoint) => p?.label || p?.bucket || ''
</script>

<template>
  <section v-if="point" class="key-trend" aria-label="API Key 调用趋势">
    <div class="legend" aria-label="API Key 图例">
      <button v-for="key in lines" :key="key.id" type="button" :aria-pressed="activeKey === key.id" @click="activeKey = activeKey === key.id ? '' : key.id"><i :style="{ background: chartSwatch(key.color) }" />{{ key.alias }}</button>
      <span v-if="compare">虚线：前一周期</span>
    </div>
    <div class="plot" tabindex="0" role="group" aria-label="调用量趋势，使用左右方向键查看时段" @pointerleave="hovered = null"
      @keydown="moveChartIndex($event, index, points.length, i => { selected = i; hovered = null })" @blur="hovered = null">
      <span class="axis top" v-if="top">{{ formatBusinessNumber(top) }}</span><span class="axis zero">0</span>
      <div class="frame">
        <svg :key="rangeKey" class="chart-enter" viewBox="0 0 100 100" preserveAspectRatio="none">
          <ChartPaintDefs :paint-id="paintId" />
          <path d="M0 8H100 M0 51H100 M0 94H100" class="grid" vector-effect="non-scaling-stroke" />
          <line v-if="hovered !== null" :x1="x" :x2="x" y1="8" y2="94" class="grid" vector-effect="non-scaling-stroke" />
          <g v-for="key in lines" :key="key.id" :style="{ color: key.color, opacity: activeKey && activeKey !== key.id ? .22 : 1 }">
            <path v-if="lines.length === 1 || activeKey === key.id" v-for="path in key.plot.current.paths" :key="`area:${path}`" :d="areaPath(path)" :fill="paint(key.color, 'area')" class="area" />
            <g v-for="(layer, i) in [key.plot.previous, key.plot.current]" :key="i" :class="i === 0 ? 'previous' : 'current'">
              <path v-for="(path, j) in layer.paths" :key="`line:${layer.pathKeys[j]}`" :d="path" :style="{ d: motionPath(path) }" class="line" vector-effect="non-scaling-stroke" />
              <path v-for="dot in layer.dots" :key="`dot:${key.points[dot.index].bucket}`" :d="`M${dot.x},${dot.y}h.001`" :style="{ d: motionPath(`M${dot.x},${dot.y}h.001`) }" :class="['dot', { active: dot.index === index }]" vector-effect="non-scaling-stroke" />
            </g>
          </g>
        </svg>
        <div class="hit"><div v-for="(p, i) in points" :key="p.bucket" @pointerenter="hovered = i" /></div>
        <div v-if="hovered !== null" class="tooltip" :class="{ left: x > 50 }"><strong>{{ label(point) }}</strong>
          <div v-for="key in counts" :key="key.id" class="counts"><span><i :style="{ background: chartSwatch(key.color) }" />{{ key.alias }}</span><span>{{ count(key.point?.count) }}</span><small v-if="compare">前一周期 {{ count(key.point?.previousCount) }}</small></div>
        </div>
      </div>
    </div>
    <div class="dates" aria-hidden="true"><span v-for="i in bucketTicks(points.length)" :key="i">{{ label(points[i]) }}</span></div>
    <div class="controls"><div class="selected-counts" aria-live="polite"><strong>{{ label(point) }}</strong><span v-for="key in counts" :key="key.id">{{ key.alias }}：{{ count(key.point?.count) }}</span></div></div>
  </section>
</template>

<style scoped>
.key-trend { min-width: 0; display: flex; flex: 1; flex-direction: column; }
.legend,.dates,.controls,.selected-counts { display: flex; gap: 6px 10px; flex-wrap: wrap; align-items: center; min-width: 0; }
.legend,.dates,.selected-counts { color: var(--pro-muted); font-size: 12px; }
.legend button,.controls button { color: var(--pro-primary); background: transparent; border: 0; cursor: pointer; padding: 3px; font: inherit; }
.legend button { overflow-wrap: anywhere; }
.legend button[aria-pressed='true'] { background: var(--pro-tint); border-radius: 5px; }
i { display: inline-block; border-radius: 2px; width: 8px; height: 8px; margin-inline-end: 5px; }
.plot { position: relative; min-height: 162px; flex: 1; margin-top: 8px; }
.frame { position: absolute; inset: 0 0 0 4.6em; }
.axis { position: absolute; left: 0; font-size: 11px; color: var(--pro-muted); transform: translateY(-50%); }
.axis.top { top: 8%; } .axis.zero { top: 94%; }
svg,.hit { position: absolute; inset: 0; width: 100%; height: 100%; }
.grid { stroke: var(--pro-line); fill: none; }
.line,.dot { fill: none; stroke: currentColor; stroke-width: 2; }
.line { filter: drop-shadow(0 0 3px var(--pro-chart-halo)); }
.area { pointer-events: none; }
.plot:focus-visible { outline: 2px solid var(--pro-primary); outline-offset: 3px; }
.dot { stroke-linecap: round; stroke-width: 3; } .dot.active { stroke-width: 6; }
.previous { opacity: .65; } .previous .line { stroke-dasharray: 3 3; }
.hit { display: flex; } .hit div { flex: 1; min-width: 0; }
.tooltip { position: absolute; top: 4px; right: 4px; z-index: 1; display: grid; gap: 4px; pointer-events: none; min-width: min(145px, 94%); max-width: 94%; padding: 7px 9px; border: 1px solid var(--pro-line); border-radius: 6px; background: var(--pro-surface); color: var(--pro-text); box-shadow: var(--pro-shadow); font-size: 12px; }
.tooltip.left { right: auto; left: 4px; }
.counts { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 0 6px; overflow-wrap: anywhere; } .counts small { grid-column: 1 / -1; color: var(--pro-muted); }
.dates,.controls { justify-content: space-between; } .dates { margin-left: 4.6em; }
.controls { margin-top: 8px; } .controls input { accent-color: var(--pro-primary); min-width: 0; max-width: 55%; }
.controls button:disabled { opacity: .5; cursor: default; }
.selected-counts { overflow-wrap: anywhere; }
@media (prefers-reduced-motion: no-preference) {
  .chart-enter, .line { animation: key-chart-enter 350ms ease-out; }
  .line, .dot { transition: d 350ms ease-out; }
}
@keyframes key-chart-enter { from { opacity: 0; } }
</style>
