<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { UserOverviewDay } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import { taskSeries, trendPlot } from './trend'

const props = defineProps<{ days: UserOverviewDay[]; kind: 'tasks' | 'points'; busy?: boolean }>()
const emit = defineEmits<{ open: [] }>()
const isTask = computed(() => props.kind === 'tasks')
const activeIndex = ref(0)
watch(() => props.days, days => { activeIndex.value = Math.max(0, days.length - 1) }, { immediate: true })
const activeDay = computed(() => props.days[activeIndex.value])
const plot = computed(() => trendPlot(props.days, props.kind))
const showData = ref(false)
const dayTicks = computed(() => [...new Set([0, Math.floor(props.days.length / 2), props.days.length - 1])].filter(i => i >= 0 && i < props.days.length))
</script>

<template>
  <a-card class="trend-card" :title="isTask ? '每日生成任务' : '每日净消耗积分'">
    <template #extra><a-button type="link" size="small" :disabled="busy" @click="emit('open')">{{ isTask ? '任务列表' : '积分流水' }} →</a-button></template>
    <p class="trend-description">{{ isTask ? '按任务创建日统计，包含文本、图片和视频。' : '按账本入账日统计；退还多于实扣时显示负数。' }}</p>
    <div v-if="isTask" class="chart-legend">
      <span v-for="series in taskSeries" :key="series.key"><i :style="{ background: series.color }" />{{ series.label }}</span>
    </div>
    <div v-else class="chart-legend"><span><i class="point-dot" />净消耗（实扣 − 退还）</span></div>
    <div v-if="activeDay" class="plot-layout" aria-hidden="true">
      <div class="plot-scale">
        <span v-for="tick in plot.ticks" :key="tick.position" :style="{ top: `${tick.position}%` }" :title="formatBusinessNumber(tick.label)">{{ formatBusinessNumber(tick.label) }}</span>
      </div>
      <div class="plot-frame">
        <svg viewBox="0 0 100 100" preserveAspectRatio="none">
          <path d="M0 4H100 M0 50H100 M0 96H100" class="chart-grid" vector-effect="non-scaling-stroke" />
          <line x1="0" x2="100" :y1="plot.baseline" :y2="plot.baseline" class="chart-baseline" vector-effect="non-scaling-stroke" />
          <line :x1="plot.x(activeIndex)" :x2="plot.x(activeIndex)" y1="4" y2="96" class="chart-marker" vector-effect="non-scaling-stroke" />
          <template v-if="isTask">
            <rect v-for="bar in plot.bars" :key="`${bar.index}-${bar.key}`" :x="bar.left" :y="bar.top" :width="bar.width" :height="bar.height" :fill="bar.color" />
          </template>
          <polyline v-else :points="plot.line" class="chart-line" vector-effect="non-scaling-stroke" />
        </svg>
        <div class="plot-hit-areas">
          <span v-for="(day, i) in days" :key="day.date" @pointerenter="activeIndex = i" @click="activeIndex = i" />
        </div>
      </div>
      <div class="chart-dates"><span v-for="i in dayTicks" :key="i">{{ days[i].date.slice(5) }}</span></div>
    </div>
    <div v-if="activeDay" class="chart-focus">
      <label>
        查看日期
        <input v-model.number="activeIndex" type="range" min="0" :max="days.length - 1" :aria-valuetext="activeDay.date" />
      </label>
      <div class="chart-values">
        <strong>{{ activeDay.date }}</strong>
        <template v-if="isTask"><span v-for="series in taskSeries" :key="series.key">{{ series.label }} {{ formatBusinessNumber(activeDay[series.key]) }}</span></template>
        <template v-else><span>净消耗 {{ formatBusinessNumber(activeDay.net_points) }}</span><span>实扣 {{ formatBusinessNumber(activeDay.charged_points) }}</span><span>已退 {{ formatBusinessNumber(activeDay.refunded_points) }}</span></template>
      </div>
    </div>
    <a-empty v-else description="暂无趋势数据" />
    <button v-if="days.length" class="data-toggle" type="button" :aria-expanded="showData" @click="showData = !showData">{{ showData ? '收起明细' : '查看每日明细' }}</button>
    <table v-if="showData && days.length" class="trend-table" data-local-table-scroll :aria-label="isTask ? '每日生成明细' : '每日积分明细'">
      <thead><tr><th scope="col">日期</th><template v-if="isTask"><th v-for="series in taskSeries" :key="series.key" scope="col">{{ series.label }}</th></template><template v-else><th scope="col">净消耗</th><th scope="col">实扣</th><th scope="col">已退</th></template></tr></thead>
      <tbody><tr v-for="day in days" :key="day.date" data-workspace-data-row><th scope="row">{{ day.date }}</th><template v-if="isTask"><td v-for="series in taskSeries" :key="series.key">{{ formatBusinessNumber(day[series.key]) }}</td></template><template v-else><td>{{ formatBusinessNumber(day.net_points) }}</td><td>{{ formatBusinessNumber(day.charged_points) }}</td><td>{{ formatBusinessNumber(day.refunded_points) }}</td></template></tr></tbody>
    </table>
  </a-card>
</template>

<style scoped>
.trend-card { min-width: 0; }
.trend-description { color: var(--pro-muted); font-size: 13px; margin-bottom: 12px; }
.chart-legend, .chart-dates, .chart-values { display: flex; flex-wrap: wrap; gap: 8px 14px; font-size: 12px; color: var(--pro-muted); }
.chart-legend span { display: inline-flex; align-items: center; gap: 5px; }
.chart-legend i { width: 9px; height: 9px; border-radius: 2px; background: var(--pro-primary); }
.plot-layout { display: grid; grid-template-columns: auto minmax(0, 1fr); column-gap: 7px; margin-top: 8px; }
.plot-frame, .plot-scale { height: 146px; position: relative; }
.plot-scale { display: grid; }
.plot-scale span { position: relative; grid-area: 1 / 1; transform: translateY(-.6em); max-width: 90px; line-height: 1.25; text-align: end; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--pro-muted); font-size: 11px; align-self: start; }
.plot-frame svg, .plot-hit-areas { position: absolute; inset: 0; width: 100%; height: 100%; }
.plot-hit-areas { display: flex; }
.plot-hit-areas span { flex: 1; min-width: 0; }
.chart-grid, .chart-baseline, .chart-marker, .chart-line { fill: none; }
.chart-grid { stroke: var(--pro-line); }
.chart-baseline { stroke: var(--pro-muted); }
.chart-marker { stroke: var(--pro-series-secondary); stroke-opacity: .65; stroke-dasharray: 3 3; }
.chart-line { stroke: var(--pro-primary); stroke-width: 2.2; stroke-linejoin: round; stroke-linecap: round; }
.chart-dates { grid-column: 2; justify-content: space-between; }
.chart-focus { display: grid; gap: 7px; margin-top: 14px; background: var(--pro-subtle); border-radius: 8px; padding: 8px 10px; }
.chart-focus label { display: flex; align-items: center; gap: 8px; color: var(--pro-muted); font-size: 12px; }
.chart-focus input { flex: 1; min-width: 0; accent-color: var(--pro-primary); }
.data-toggle { border: 0; background: none; color: var(--pro-primary); padding: 6px 0 0; cursor: pointer; font: inherit; font-size: 12px; }
.trend-table { width: 100%; margin-top: 8px; font-size: 12px; font-variant-numeric: tabular-nums; }
.trend-table th, .trend-table td { padding: 4px 5px; text-align: start; border-bottom: 1px solid var(--pro-line); overflow-wrap: anywhere; }
</style>
