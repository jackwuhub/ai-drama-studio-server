<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import ModelIcon from '../../components/ModelIcon.vue'
import { formatBusinessNumber, formatBusinessPercent } from '../../shared/business-number.ts'
import KeyTrendChart from './KeyTrendChart.vue'
import {
  bucketSlots, bucketTicks, donutArc, keyCountTrend, modelCallDonut, modelNetStack, motionPath, otherModel, usageModelColors,
  type KeyTrendPoint, type ModelCallSeries, type ModelNetBucket, type UsageBucketSelection,
} from './presentation'

const props = defineProps<{
  modelCalls: readonly ModelCallSeries[]
  keyTrend: readonly KeyTrendPoint[]
  keyTrends?: readonly { id: string; alias: string; points: readonly KeyTrendPoint[] }[]
  modelNet: readonly ModelNetBucket[]
  selectedModel?: string | null
  compare?: boolean
  loading?: boolean
  hasData?: boolean
  rangeKey?: string
}>()
const emit = defineEmits<{
  'select-model': [model: string | null]
  'select-bucket': [selection: UsageBucketSelection]
}>()

const bucketLabel = (item: { bucket: string; label?: string }) => item.label || item.bucket
const modelLabel = (item: { model: string; label?: string }) => item.label || (item.model === otherModel ? '其他模型' : item.model)
const donut = computed(() => modelCallDonut(props.modelCalls))
const color = computed(() => usageModelColors(donut.value.top, props.modelNet))
const other = computed(() => donut.value.slices.find(slice => slice.model === otherModel))
const showOther = ref(false)
const hoverModel = ref<string>()
const hoverSlice = computed(() => donut.value.slices.find(slice => slice.model === hoverModel.value))
const selectedCall = computed(() => props.modelCalls.find(item => item.model === props.selectedModel))
const donutFocus = computed(() => hoverSlice.value ?? selectedCall.value)

function sliceSelected(slice: (typeof donut.value.slices)[number]) {
  return slice.model === props.selectedModel || slice.members.some(member => member.model === props.selectedModel)
}

function toggleModel(model: string) {
  if (model === otherModel && other.value?.members.length) showOther.value = !showOther.value
  emit('select-model', props.selectedModel === model ? null : model)
}

const keyPlot = computed(() => keyCountTrend(props.keyTrend, !!props.compare))
const keyIndex = ref(0)
const keyHover = ref(false)
watch(() => props.keyTrend, (points, previous) => {
  const retained = points.findIndex(point => point.bucket === previous?.[keyIndex.value]?.bucket)
  keyIndex.value = retained >= 0 ? retained : Math.max(0, points.length - 1)
  keyHover.value = false
}, { immediate: true })
const keyPoint = computed(() => props.keyTrend[keyIndex.value])
const keyValues = computed(() => [
  { label: '当前周期', value: keyPoint.value?.count, className: 'current-swatch' },
  ...(props.compare ? [{ label: '前一周期', value: keyPoint.value?.previousCount, className: 'previous-swatch' }] : []),
])

function inspectKey(index: number) {
  keyIndex.value = index
  keyHover.value = true
}

function openKey(index: number) {
  const point = props.keyTrend[index]
  if (!point) return
  keyIndex.value = index
  if (point.count == null) return
  emit('select-bucket', { bucket: point.bucket, source: 'key-trend' })
}

const netPlot = computed(() => modelNetStack(props.modelNet))
const netSlot = computed(() => bucketSlots(props.modelNet.length))
const netIndex = ref(0)
const netModel = ref('')
const netHover = ref(false)
const netBucket = computed(() => props.modelNet[netIndex.value])
const netPoint = computed(() => netBucket.value?.models.find(model => model.model === netModel.value))
watch(() => props.modelNet, (buckets, previous) => {
  const retained = buckets.findIndex(bucket => bucket.bucket === previous?.[netIndex.value]?.bucket)
  netIndex.value = retained >= 0 ? retained : Math.max(0, buckets.length - 1)
}, { immediate: true })
watch(netBucket, bucket => {
  if (netModel.value && !bucket?.models.some(item => item.model === netModel.value)) netModel.value = ''
})
watch(() => props.selectedModel, selected => {
  netModel.value = netBucket.value?.models.find(item => item.model === selected)?.model ?? ''
}, { immediate: true })

function inspectNet(index: number, model = '') {
  netIndex.value = index
  netModel.value = model
}

function openNet(index: number, model?: string) {
  const bucket = props.modelNet[index]
  if (!bucket) return
  inspectNet(index, model)
  if (model === otherModel || bucket.incomplete) return
  emit('select-bucket', model ? { bucket: bucket.bucket, source: 'model-net', model } : { bucket: bucket.bucket, source: 'model-net' })
}

// A near-zero label can overlap an extreme on very asymmetric stacks; keep zero and the far extreme.
const netTicks = computed(() => netPlot.value.ticks.filter(tick => tick.label === '0' || Math.abs(netPlot.value.baseline - tick.position) >= 10))
</script>

<template>
  <div class="usage-grid" :aria-busy="loading">
    <a-card class="usage-card" title="模型调用量" :loading="loading && !hasData">
      <p class="chart-caption">统计所有渠道，显示调用量最高的 5 个模型。</p>
      <div v-if="donut.total" class="donut-layout">
        <div class="donut-graphic" aria-hidden="true" @pointerleave="hoverModel = undefined">
          <svg :key="rangeKey" class="chart-enter" viewBox="0 0 100 100">
            <circle cx="50" cy="50" r="40" fill="none" stroke="var(--pro-line)" stroke-width="12" />
            <path v-for="slice in donut.slices" :key="slice.model" :d="donutArc(slice.start, slice.length)"
              fill="none" :stroke="color(slice.model)" stroke-width="12" :style="{ d: motionPath(donutArc(slice.start, slice.length)) }"
              :class="['donut-slice', { dimmed: selectedModel != null && !sliceSelected(slice) }]"
              @pointerenter="hoverModel = slice.model" @click="toggleModel(slice.model)" />
          </svg>
          <div class="donut-total">
            <strong>{{ formatBusinessNumber(donutFocus?.count ?? donut.total) }}</strong>
            <div class="donut-focus">
              <ModelIcon v-if="donutFocus && donutFocus.model !== otherModel" :model-id="donutFocus.model" size="small" />
              <span>{{ donutFocus ? modelLabel(donutFocus) : '总调用量' }}</span>
            </div>
          </div>
        </div>
        <div class="donut-legend" role="group" aria-label="按模型查看调用量">
          <button v-for="slice in donut.slices" :key="slice.model" type="button" class="legend-item"
            :aria-pressed="slice.model === selectedModel"
            :aria-expanded="slice.model === otherModel && slice.members.length ? showOther : undefined"
            :class="{ 'is-selected': sliceSelected(slice) }"
            :title="modelLabel(slice)" @click="toggleModel(slice.model)">
            <i :style="{ background: color(slice.model) }" aria-hidden="true" />
            <ModelIcon v-if="slice.model !== otherModel" :model-id="slice.model" size="small" />
            <span class="legend-name">{{ slice.label || slice.model }}</span>
            <strong>{{ formatBusinessNumber(slice.count) }}</strong>
            <span class="legend-share">{{ formatBusinessPercent(slice.count * 100 / donut.total) }}</span>
          </button>
        </div>
      </div>
      <a-empty v-else description="暂无模型调用" />
      <div v-if="showOther && other?.members.length" class="other-models" role="group" aria-label="其他模型明细">
        <button v-for="model in other.members" :key="model.model" type="button" class="legend-item"
          :aria-pressed="model.model === selectedModel" :title="modelLabel(model)" @click="toggleModel(model.model)">
          <i :style="{ background: color(model.model) }" aria-hidden="true" />
          <ModelIcon :model-id="model.model" size="small" />
          <span class="legend-name">{{ modelLabel(model) }}</span><strong>{{ formatBusinessNumber(model.count) }}</strong>
        </button>
      </div>
    </a-card>

    <a-card class="usage-card" title="API Key 调用量趋势" :loading="loading && !hasData">
      <p class="chart-caption">每把 API Key 一条线，使用同一刻度。悬浮查看各 Key 名称和请求量。</p>
      <div v-if="keyTrends?.length" class="key-trends">
        <KeyTrendChart :series="keyTrends" :compare="compare" :range-key="rangeKey"
          @details="(bucket, keyId) => emit('select-bucket', { bucket, source: 'key-trend', ...(keyId ? { keyId } : {}) })" />
      </div>
      <template v-else-if="keyTrends === undefined && keyPoint">
        <div class="series-legend"><span><i class="current-swatch" />当前周期</span><span v-if="compare"><i class="previous-swatch" />前一周期</span></div>
        <div class="plot-layout" aria-hidden="true">
          <div class="plot-scale">
            <span v-for="tick in keyPlot.ticks" :key="tick.position" :style="{ top: `${tick.position}%` }">{{ formatBusinessNumber(tick.label) }}</span>
          </div>
          <div class="plot-frame key-frame" @pointerleave="keyHover = false">
            <svg :key="rangeKey" class="chart-enter" viewBox="0 0 100 100" preserveAspectRatio="none">
              <path d="M0 8H100 M0 51H100 M0 94H100" class="chart-grid" vector-effect="non-scaling-stroke" />
              <line :x1="keyPlot.x(keyIndex)" :x2="keyPlot.x(keyIndex)" y1="8" y2="94" class="chart-marker" vector-effect="non-scaling-stroke" />
              <path v-for="(path, i) in keyPlot.previous.paths" :key="`prev-line:${keyPlot.previous.pathKeys[i]}`" :d="path" :style="{ d: motionPath(path) }" class="previous-line" vector-effect="non-scaling-stroke" />
              <path v-for="(path, i) in keyPlot.current.paths" :key="`curr-line:${keyPlot.current.pathKeys[i]}`" :d="path" :style="{ d: motionPath(path) }" class="current-line" vector-effect="non-scaling-stroke" />
              <path v-for="dot in keyPlot.previous.dots" :key="`prev-dot:${keyTrend[dot.index].bucket}`" :d="`M${dot.x},${dot.y}h.001`" :style="{ d: motionPath(`M${dot.x},${dot.y}h.001`) }" :class="['previous-dot', { 'active-dot': dot.index === keyIndex }]" vector-effect="non-scaling-stroke" />
              <path v-for="dot in keyPlot.current.dots" :key="`curr-dot:${keyTrend[dot.index].bucket}`" :d="`M${dot.x},${dot.y}h.001`" :style="{ d: motionPath(`M${dot.x},${dot.y}h.001`) }" :class="['current-dot', { 'active-dot': dot.index === keyIndex }]" vector-effect="non-scaling-stroke" />
            </svg>
            <div class="key-hit-areas">
              <div v-for="(point, i) in keyTrend" :key="point.bucket" :class="['key-target', { unavailable: point.count == null }]"
                @pointerenter="inspectKey(i)" @click="openKey(i)" />
            </div>
            <div v-if="keyHover" class="plot-tooltip key-tooltip" :class="{ 'tooltip-left': keyPlot.x(keyIndex) > 50 }">
              <strong>{{ bucketLabel(keyPoint) }}</strong>
              <div v-for="series in keyValues" :key="series.label" class="key-tooltip-row">
                <span :class="['series-name', series.className]">{{ series.label }}</span>
                <span>{{ formatBusinessNumber(series.value) }}</span>
              </div>
            </div>
          </div>
          <div class="chart-dates"><span v-for="i in bucketTicks(keyTrend.length)" :key="i">{{ bucketLabel(keyTrend[i]) }}</span></div>
        </div>
        <div class="chart-focus">
          <div class="chart-controls">
            <label>调用时段 <input v-model.number="keyIndex" type="range" min="0" :max="keyTrend.length - 1" :aria-valuetext="bucketLabel(keyPoint)" /></label>
            <button type="button" class="detail-action" :disabled="keyPoint.count == null" @click="openKey(keyIndex)">查看明细 →</button>
          </div>
          <div class="chart-values"><strong>{{ bucketLabel(keyPoint) }}</strong><span>当前 {{ formatBusinessNumber(keyPoint.count) }}</span><span v-if="compare">前一周期 {{ formatBusinessNumber(keyPoint.previousCount) }}</span></div>
        </div>
      </template>
      <a-empty v-else description="暂无 API Key 调用趋势" />
    </a-card>

    <a-card class="usage-card net-card" title="按模型统计净积分消耗" :loading="loading && !hasData">
      <template #extra><button v-if="selectedModel != null" type="button" class="detail-action" @click="emit('select-model', null)">清除模型高亮</button></template>
      <p class="chart-caption">统计所有渠道。净消耗 = 实扣积分 − 退还积分，负值显示在零线下方；阴影表示数据不完整。</p>
      <template v-if="netBucket">
        <div class="plot-layout" aria-hidden="true">
          <div class="plot-scale">
            <span v-for="tick in netTicks" :key="tick.position" :style="{ top: `${tick.position}%` }" :title="formatBusinessNumber(tick.label)">{{ formatBusinessNumber(tick.label) }}</span>
          </div>
          <div class="plot-frame net-frame" @pointerleave="netHover = false">
            <svg :key="rangeKey" class="chart-enter" viewBox="0 0 100 100" preserveAspectRatio="none">
              <path d="M0 8H100 M0 51H100 M0 94H100" class="chart-grid" vector-effect="non-scaling-stroke" />
              <rect v-for="(bucket, i) in modelNet" :key="bucket.bucket" :x="netSlot.step * i" y="0" :width="netSlot.step" height="100"
                :class="['plot-target', { incomplete: bucket.incomplete }]" @pointerenter="netHover = false; inspectNet(i)" @click="openNet(i)" />
              <line :x1="netPlot.x(netIndex)" :x2="netPlot.x(netIndex)" y1="8" y2="94" class="chart-marker" vector-effect="non-scaling-stroke" />
              <path :d="`M0 ${netPlot.baseline}H100`" :style="{ d: motionPath(`M0 ${netPlot.baseline}H100`) }" class="chart-baseline" vector-effect="non-scaling-stroke" />
              <rect v-for="bar in netPlot.bars" :key="JSON.stringify([modelNet[bar.index].bucket, bar.model])" :x="bar.left" :y="bar.top" :width="bar.width" :height="bar.height"
                :style="{ x: `${bar.left}px`, y: `${bar.top}px`, width: `${bar.width}px`, height: `${bar.height}px` }"
                :fill="color(bar.model)" :class="['net-segment', { dimmed: selectedModel != null && selectedModel !== bar.model, aggregate: bar.model === otherModel }]"
                @pointerenter="inspectNet(bar.index, bar.model); netHover = true" @click="openNet(bar.index, bar.model)" />
            </svg>
            <div v-if="netHover && netPoint" class="plot-tooltip" :class="{ 'tooltip-left': netPlot.x(netIndex) > 50 }">
              <strong class="focused-model">
                <ModelIcon v-if="netPoint.model !== otherModel" :model-id="netPoint.model" size="small" />
                <span>{{ modelLabel(netPoint) }}</span>
              </strong>
              <span>实扣 {{ formatBusinessNumber(netPoint.charge) }} · 已退 {{ formatBusinessNumber(netPoint.refund) }} · 净消耗 {{ formatBusinessNumber(netPoint.net) }}</span>
            </div>
          </div>
          <div class="chart-dates"><span v-for="i in bucketTicks(modelNet.length)" :key="i">{{ bucketLabel(modelNet[i]) }}</span></div>
        </div>
        <div class="chart-focus">
          <div class="chart-controls">
            <label>积分时段 <input v-model.number="netIndex" type="range" min="0" :max="modelNet.length - 1" :aria-valuetext="bucketLabel(netBucket)" /></label>
            <div class="model-control">
              <span>模型</span>
              <a-select v-model:value="netModel" size="small" aria-label="筛选积分模型" class="net-model-select" :virtual="false">
                <a-select-option value="">全部模型</a-select-option>
                <a-select-option v-for="model in netBucket.models" :key="model.model" :value="model.model">
                  <span class="model-option" :title="modelLabel(model)">
                    <ModelIcon v-if="model.model !== otherModel" :model-id="model.model" size="small" />
                    <span>{{ modelLabel(model) }}</span>
                  </span>
                </a-select-option>
              </a-select>
            </div>
            <button v-if="netModel === otherModel" type="button" class="detail-action" :disabled="netBucket.incomplete" @click="openNet(netIndex)">查看时段明细 →</button>
            <button v-else type="button" class="detail-action" :disabled="netBucket.incomplete" @click="openNet(netIndex, netModel)">查看明细 →</button>
          </div>
          <div class="chart-values">
            <strong>{{ bucketLabel(netBucket) }}</strong>
            <span v-if="netBucket.incomplete">数据不完整</span>
            <template v-if="netPoint">
              <span class="focused-model">
                <i :style="{ background: color(netPoint.model) }" aria-hidden="true" />
                <ModelIcon v-if="netPoint.model !== otherModel" :model-id="netPoint.model" size="small" />
                <span>{{ modelLabel(netPoint) }}</span>
              </span>
              <span>净消耗 {{ formatBusinessNumber(netPoint.net) }}</span><span>实扣 {{ formatBusinessNumber(netPoint.charge) }}</span><span>已退 {{ formatBusinessNumber(netPoint.refund) }}</span>
            </template>
            <span v-else-if="!netBucket.models.length && !netBucket.incomplete">无积分消耗</span>
            <span v-else-if="netBucket.models.length">选择模型查看实扣与退还。</span>
          </div>
        </div>
      </template>
      <a-empty v-else description="暂无净积分消耗数据" />
    </a-card>
  </div>
</template>

<style scoped>
.key-trends { min-width: 0; }
.usage-grid { display: grid; grid-template-columns: minmax(0, 5fr) minmax(0, 6fr); gap: 14px; }
.usage-card { container-type: inline-size; min-width: 0; border-radius: 12px; box-shadow: var(--pro-shadow); }
.usage-card :deep(.ant-card-head) { min-height: 48px; }
.usage-card :deep(.ant-card-head-title) { white-space: normal; }
.net-card { grid-column: 1 / -1; }
.chart-caption { margin: 0 0 14px; font-size: 13px; color: var(--pro-muted); }
.donut-layout { display: grid; grid-template-columns: minmax(0, 174px) minmax(0, 1fr); align-items: center; gap: 12px; }
.donut-graphic { position: relative; display: grid; max-width: 174px; width: 100%; justify-self: center; }
.donut-graphic svg { display: block; width: 100%; }
.donut-slice { pointer-events: visibleStroke; cursor: pointer; }
.donut-slice:hover { stroke-width: 15px; }
.donut-total { position: absolute; inset: 0; margin: auto; width: 64%; height: fit-content; display: grid; text-align: center; pointer-events: none; line-height: 1.25; }
.donut-total strong { color: var(--pro-text); font-size: clamp(14px, 2vw, 23px); font-variant-numeric: tabular-nums; }
.donut-focus { display: flex; align-items: center; justify-content: center; gap: 4px; min-width: 0; }
.donut-focus > span:last-child { min-width: 0; font-size: 11px; color: var(--pro-muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.donut-legend, .other-models { display: grid; grid-template-columns: minmax(0, 1fr); min-width: 0; gap: 3px; }
.other-models { margin-top: 10px; padding-top: 9px; border-top: 1px solid var(--pro-line); max-height: 200px; overflow: auto; }
.legend-item { width: 100%; min-width: 0; display: flex; flex-wrap: wrap; gap: 3px 7px; align-items: center; text-align: start; border: 1px solid transparent; border-radius: 6px; padding: 4px 6px; background: transparent; color: var(--pro-text); cursor: pointer; font: inherit; font-size: 12px; }
.legend-item:hover, .legend-item.is-selected, .legend-item[aria-pressed='true'] { background: var(--pro-info-bg); border-color: var(--pro-info-line); }
.legend-item i, .focused-model i { flex: none; width: 9px; height: 9px; border-radius: 2px; }
.legend-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.legend-item strong, .legend-share { flex: none; font-variant-numeric: tabular-nums; }
.legend-share { max-width: 100%; overflow-wrap: anywhere; text-align: end; color: var(--pro-muted); }
.series-legend, .chart-dates, .chart-values { display: flex; flex-wrap: wrap; gap: 5px 14px; font-size: 12px; color: var(--pro-muted); }
.series-legend span, .series-name, .focused-model { display: inline-flex; align-items: center; gap: 5px; }
.focused-model { min-width: 0; overflow-wrap: anywhere; }
.series-legend i, .series-name::before { flex: none; content: ''; width: 15px; border-top: 2px solid var(--pro-series); }
.series-legend i.previous-swatch, .series-name.previous-swatch::before { border-top: 2px dashed var(--pro-series-secondary); }
.plot-layout { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 4px 7px; margin-top: 8px; }
.plot-scale { display: grid; position: relative; }
.plot-scale span { grid-area: 1 / 1; position: relative; align-self: start; transform: translateY(-50%); max-width: 7em; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; text-align: end; font-size: 11px; color: var(--pro-muted); }
.plot-frame { position: relative; height: clamp(136px, 14vw, 182px); }
.net-frame { height: clamp(160px, 15vw, 210px); }
.plot-frame svg { position: absolute; inset: 0; width: 100%; height: 100%; }
.key-frame svg { pointer-events: none; }
.key-hit-areas { position: absolute; inset: 0; display: flex; }
.key-target { flex: 1 0 0; min-width: 0; cursor: pointer; }
.key-target:hover { background: color-mix(in srgb, var(--pro-series) 9%, transparent); }
.key-target.unavailable { cursor: default; }
.chart-grid, .chart-marker, .chart-baseline, .previous-line, .current-line, .current-dot, .previous-dot { fill: none; pointer-events: none; }
.chart-grid { stroke: var(--pro-line); }
.chart-marker { stroke: var(--pro-series-secondary); stroke-opacity: .65; stroke-dasharray: 3 3; }
.chart-baseline { stroke: var(--pro-muted); }
.current-line, .current-dot { stroke: var(--pro-series); }
.previous-line, .previous-dot { stroke: var(--pro-series-secondary); }
.previous-line { stroke-dasharray: 5 4; }
.previous-line, .current-line { stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; }
.current-dot, .previous-dot { stroke-width: 4; stroke-linecap: round; }
.active-dot { stroke-width: 7; }
.plot-target { fill: transparent; cursor: pointer; }
.plot-target.incomplete { fill: var(--pro-muted); fill-opacity: .2; }
.plot-target.incomplete { cursor: default; }
.net-segment { cursor: pointer; }
.net-segment.aggregate { cursor: default; }
.net-segment:hover { stroke: var(--pro-text); stroke-width: 1px; vector-effect: non-scaling-stroke; }
.plot-tooltip { position: absolute; top: 4px; right: 4px; max-width: calc(100% - 8px); display: grid; gap: 4px; pointer-events: none; padding: 7px 9px; border: 1px solid var(--pro-control-line); border-radius: 8px; background: var(--pro-elevated); color: var(--pro-text); font-size: 12px; overflow-wrap: anywhere; box-shadow: var(--pro-shadow); }
.plot-tooltip.tooltip-left { left: 4px; right: auto; }
.key-tooltip-row { display: flex; justify-content: space-between; gap: 5px 12px; font-variant-numeric: tabular-nums; }
.dimmed:not(:hover) { opacity: .27; }
.chart-dates { grid-column: 2; justify-content: space-between; gap: 4px; }
.chart-dates span { min-width: 0; overflow-wrap: anywhere; }
.chart-focus { display: grid; gap: 5px; margin-top: 12px; background: var(--pro-subtle); border: 1px solid var(--pro-line); border-radius: 8px; padding: 8px 10px; }
.chart-controls { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: center; }
.chart-controls label { min-width: min(150px, 100%); display: flex; align-items: center; gap: 6px; color: var(--pro-muted); font-size: 12px; }
.chart-controls label:first-child { flex: 1; }
.chart-controls input { flex: 1; min-width: 0; margin: 0; accent-color: var(--pro-primary); }
.model-control { display: flex; align-items: center; gap: 6px; color: var(--pro-muted); font-size: 12px; }
.net-model-select { width: clamp(112px, 34vw, 248px); }
.model-option { display: inline-flex; align-items: center; gap: 5px; max-width: 100%; vertical-align: middle; }
.model-option > span:last-child { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.chart-values { overflow-wrap: anywhere; }
.detail-action { border: 0; background: none; border-radius: 4px; color: var(--pro-primary); padding: 3px 4px; cursor: pointer; font: inherit; font-size: 12px; }
.detail-action:hover { text-decoration: underline; }
.detail-action:disabled { color: var(--pro-muted); cursor: not-allowed; text-decoration: none; }
.legend-item:focus-visible, .detail-action:focus-visible { outline: 2px solid var(--pro-primary); outline-offset: 2px; }
@media (prefers-reduced-motion: no-preference) {
  .chart-enter, .current-line, .previous-line, .net-segment, .donut-slice { animation: usage-chart-enter 350ms ease-out; }
  .donut-slice, .current-line, .previous-line, .current-dot, .previous-dot, .chart-baseline { transition: d 350ms ease-out; }
  .net-segment { transition: x 350ms ease-out, y 350ms ease-out, width 350ms ease-out, height 350ms ease-out; }
}
@keyframes usage-chart-enter { from { opacity: 0; } }
@media (max-width: 860px) { .usage-grid { grid-template-columns: minmax(0, 1fr); } }
@media (max-width: 440px) { .donut-layout { grid-template-columns: 1fr; } .chart-dates span { max-width: 33%; } }
@container (max-width: 405px) { .donut-layout { grid-template-columns: minmax(0, 1fr); } }
</style>
