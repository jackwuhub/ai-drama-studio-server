<script setup lang="ts">
import { useId } from 'vue'
import { ReloadOutlined } from '@ant-design/icons-vue'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import { generationStatusLabel } from '../generations/status'

const props = defineProps<{ counts: Record<string, number> | null; busy: boolean }>()
const emit = defineEmits<{ refresh: [] }>()
const arrowId = useId()

type FlowNode = { id: string; column: number; row: number; label?: string; note: string; filter?: boolean; tone?: 'warning' | 'danger' }
const nodes: FlowNode[] = [
  { id: 'start', column: 1, row: 1, label: '发起任务', note: '创建任务' },
  { id: 'reserved', column: 2, row: 1, note: '按需预占', filter: true },
  { id: 'submitting', column: 3, row: 1, note: '发给上游', filter: true },
  { id: 'queued', column: 4, row: 1, note: '可能先排队', filter: true },
  { id: 'running', column: 5, row: 1, note: '上游执行', filter: true },
  { id: 'result', column: 6, row: 1, label: '结果确认', note: '核对生成结果' },
  { id: 'succeeded', column: 7, row: 1, note: '结算已入账', filter: true },
  { id: 'submit_unknown', column: 3, row: 2, note: '未核实则继续等待', filter: true, tone: 'warning' },
  { id: 'failed', column: 4, row: 2, note: '确认失败或按规则结束', filter: true, tone: 'danger' },
  { id: 'resume', column: 5, row: 2, label: '查到原任务', note: '核实状态，不重新提交', tone: 'warning' },
  { id: 'settlement_pending', column: 6, row: 2, note: '暂不能入账', filter: true, tone: 'warning' },
]
type FlowEdge = { id: string; from: string; to: string; path: string; tone?: FlowNode['tone'] }
const mainEdges: FlowEdge[] = nodes.slice(1, 7).map(({ id, column }, index) => ({
  id, from: nodes[index]!.id, to: id, path: `M${(column - 2) * 100 + 65} 26 H${(column - 1) * 100 + 34}`,
}))
const branches: FlowEdge[] = [
  { id: 'submit_unknown', from: 'submitting', to: 'submit_unknown', path: 'M250 92 V114', tone: 'warning' },
  { id: 'submitting-timeout-to-failed', from: 'submitting', to: 'failed', path: 'M257 92 L266 101 H330 Q336 101 339 107 L344 116', tone: 'danger' },
  { id: 'failed', from: 'running', to: 'failed', path: 'M450 92 V95 Q450 101 444 101 H356 Q350 101 350 107 V114', tone: 'danger' },
  { id: 'settlement_pending', from: 'result', to: 'settlement_pending', path: 'M550 78 V114', tone: 'warning' },
  { id: 'settled', from: 'settlement_pending', to: 'succeeded', path: 'M565 126 H642 Q650 126 650 118 V78', tone: 'warning' },
  { id: 'resume', from: 'submit_unknown', to: 'resume', path: 'M250 194 V215 Q250 223 258 223 H442 Q450 223 450 215 V178', tone: 'warning' },
  { id: 'resume-to-result', from: 'resume', to: 'result', path: 'M465 126 H491 Q500 126 500 117 V52 Q500 44 508 44 H528 L539 38' },
  { id: 'resume-to-failed', from: 'resume', to: 'failed', path: 'M435 126 H362', tone: 'danger' },
  { id: 'timeout-to-failed', from: 'submit_unknown', to: 'failed', path: 'M265 126 H338', tone: 'danger' },
]
const edges = [...branches, ...mainEdges]
const count = (status: string) => props.counts === null ? null : (props.counts[status] ?? 0) + (status === 'failed' ? props.counts.expired ?? 0 : 0)
const hasFlow = (edge: FlowEdge) => (count(edge.from) ?? 0) > 0
</script>

<template>
  <section class="flow operator-glass-flow" aria-label="任务流转统计" :aria-busy="busy">
    <header class="flow-header">
      <div>
        <h3>任务流转</h3>
        <p>节点数字不受列表状态筛选影响 · 仅起点有任务时，流光才沿箭头向下一步移动，并非实际轨迹</p>
      </div>
      <div class="flow-actions">
        <button type="button" class="filter-pill" :disabled="busy" @click="emit('refresh')"><ReloadOutlined aria-hidden="true" />刷新数据</button>
      </div>
    </header>
    <p :id="`${arrowId}-scroll-hint`" class="flow-scroll-hint">左右滑动查看完整流程，连线和例外路径均保留。</p>
    <div class="flow-rail" tabindex="0" role="region" aria-label="完整任务流转图" :aria-describedby="`${arrowId}-description ${arrowId}-scroll-hint`">
      <p :id="`${arrowId}-description`" class="sr-only">提交待确认后，查到原任务并确认有结果，可进入结算，暂不能入账则待结算；上游明确失败则归入失败。提交中或提交待确认的请求仅在满足平台超时条件时结束并归入失败。</p>
      <div class="flow-map">
        <svg class="paths" viewBox="0 0 700 250" preserveAspectRatio="none" aria-hidden="true">
          <defs>
            <marker :id="arrowId" viewBox="0 0 6 6" refX="5" refY="3" markerWidth="5" markerHeight="5" orient="auto">
              <path d="M1 1 L5 3 L1 5" fill="none" stroke="currentColor" />
            </marker>
          </defs>
          <g v-for="edge in edges" :key="edge.id" :data-tone="edge.tone"
            :class="{ 'has-flow': hasFlow(edge) }">
            <path :d="edge.path" class="branch-line" :marker-end="`url(#${arrowId})`" />
            <path v-if="hasFlow(edge)" :d="edge.path" class="branch-light" pathLength="100" />
          </g>
        </svg>
        <span class="lane-label">例外路径</span>
        <span class="settle-label">补结算</span>
        <span class="resume-failure-label">上游明确失败</span>
        <span class="resume-success-label">已核实有结果</span>
        <span class="submit-timeout-label">提交超时结束</span>
        <span class="timeout-label">平台超时结束 → 失败</span>
        <template v-for="node in nodes" :key="node.id">
          <div class="node" :class="{ milestone: !node.filter, 'main-node': node.row === 1 }"
            :style="{ gridColumn: node.column, gridRow: node.row }" :data-tone="node.tone">
            <span class="node-marker" aria-hidden="true"><span /></span>
            <span class="node-title">{{ node.label ?? generationStatusLabel(node.id) }}</span>
            <strong v-if="node.filter && node.id !== 'succeeded'">{{ formatBusinessNumber(count(node.id)) }}</strong>
            <a-tooltip v-if="node.id === 'failed'" :trigger="['hover', 'focus']" title="处理中或查到原任务后，上游明确失败则归入失败；提交中或提交待确认满足平台超时条件后结束，也归入失败，不代表上游明确失败。">
              <small class="failure-note" tabindex="0">{{ node.note }}</small>
            </a-tooltip>
            <small v-else>{{ node.note }}</small>
          </div>
        </template>
      </div>
    </div>
  </section>
</template>

<style scoped>
.flow {
  --flow-ink: var(--pro-primary);
  container-type: inline-size;
  min-width: 0; padding: 16px 18px 10px; border: 1px solid var(--pro-line); border-radius: 14px;
  background: radial-gradient(ellipse at 38% 0%, color-mix(in srgb, var(--flow-ink) 9%, transparent), transparent 70%), var(--pro-surface);
}
.flow-header, .flow-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.flow-header { justify-content: space-between; margin-bottom: 8px; }
.flow-header h3 { margin: 0 0 2px; color: var(--pro-text); font-size: 15px; font-weight: 650; }
.flow-header p { margin: 0; color: var(--pro-muted); font-size: 12px; }
.sr-only { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); margin: 0; }
.flow-scroll-hint { display: none; }
.flow-rail { min-width: 0; overflow-x: auto; }
.flow-rail:focus-visible { outline: 2px solid var(--flow-ink); outline-offset: 2px; }
.flow-map {
  position: relative; display: grid; grid-template-columns: repeat(7, minmax(0, 1fr));
  min-width: 1000px;
  grid-template-rows: 100px minmax(150px, auto); align-items: start; justify-items: center;
}
.paths { position: absolute; inset: 0; width: 100%; height: 250px; color: var(--pro-muted); pointer-events: none; }
[data-tone='warning'] { --flow-ink: var(--pro-warning, #d99025); }
[data-tone='danger'] { --flow-ink: var(--pro-danger, #e45768); }
.branch-line, .branch-light { fill: none; vector-effect: non-scaling-stroke; }
.branch-line { stroke: color-mix(in srgb, var(--flow-ink) 39%, var(--pro-line)); stroke-width: 1.5px; }
.branch-light { display: none; stroke: color-mix(in srgb, var(--flow-ink) 48%, #c7fbff); stroke-width: 2.5px; stroke-linecap: round; }
.has-flow .branch-light { display: inline; opacity: .75; stroke-dasharray: 20 80; animation: branch-sweep 1.5s linear infinite; }
/* On white, use a saturated stroke rather than a near-white glow. */
:global(:root:not([data-theme='dark'])) .branch-light { stroke: var(--flow-ink); stroke-width: 3px; opacity: 1; }
:global(:root:not([data-theme='dark'])) .node-marker { border-color: color-mix(in srgb, var(--flow-ink) 65%, var(--pro-line)); }
:global(:root:not([data-theme='dark'])) [data-tone='warning'] { --flow-ink: var(--pro-warning-text); }
.lane-label, .settle-label, .resume-success-label, .resume-failure-label, .submit-timeout-label, .timeout-label { position: absolute; color: var(--pro-muted); font-size: 11px; white-space: nowrap; transform: translateX(-50%); }
.lane-label { left: calc(100% / 14); top: 91px; transform: translateX(-50%); }
.settle-label { left: 87%; top: 107px; }
.resume-success-label { left: calc(500% / 7); top: 137px; }
.resume-failure-label { left: calc(400% / 7); top: 106px; }
.submit-timeout-label { left: calc(300% / 7); top: 83px; color: var(--pro-danger); }
.timeout-label { left: calc(300% / 7); top: 106px; color: var(--pro-warning-text); }
.node, .filter-pill {
  position: relative; border: 1px solid transparent; color: var(--pro-muted); background: transparent; font: inherit;
  transition: background-color .18s, border-color .18s, box-shadow .18s, color .18s;
}
.filter-pill { cursor: pointer; }
.node { display: grid; justify-items: center; gap: 2px; padding: 10px 4px 3px; border-radius: 10px; white-space: nowrap; text-align: center; }
.main-node { height: 100px; align-content: start; }
.node:not(.main-node) { padding-top: 15px; }
.node-marker {
  display: grid; place-items: center; box-sizing: border-box; width: 30px; height: 30px; margin-bottom: 2px;
  border: 1px solid color-mix(in srgb, var(--flow-ink) 47%, var(--pro-line)); border-radius: 50%; background: var(--pro-surface);
}
.node:not(.main-node) .node-marker { width: 20px; height: 20px; }
.node-marker span { width: 6px; height: 6px; border-radius: 50%; background: var(--flow-ink); }
.milestone .node-marker span { width: 5px; height: 5px; border-radius: 1px; transform: rotate(45deg); }
.node-title { color: var(--pro-text); }
.node small { color: var(--pro-muted); font-size: 11px; }
.node .failure-note { cursor: help; white-space: normal; max-width: 110px; }
.node strong { color: var(--pro-text); font-size: 17px; line-height: 1.1; font-variant-numeric: tabular-nums; }
.filter-pill { display: inline-flex; align-items: center; gap: 6px; padding: 4px 11px; border-color: var(--pro-line); border-radius: 100px; }
.filter-pill:hover:not(:disabled) {
  border-color: color-mix(in srgb, var(--flow-ink) 52%, var(--pro-line)); color: var(--flow-ink); background: var(--pro-tint);
}
.flow button:focus-visible, .failure-note:focus-visible { outline: 2px solid var(--flow-ink); outline-offset: 2px; }
.flow button:disabled { cursor: wait; }
@container (width < 1000px) {
  .flow-scroll-hint { display: block; margin: 0 0 4px; font-size: 11px; color: var(--pro-muted); }
}
@keyframes branch-sweep { from { stroke-dashoffset: 0; } to { stroke-dashoffset: -100; } }
@media (prefers-reduced-motion: reduce) {
  .has-flow .branch-light { display: none; }
  .node, .filter-pill { transition: none; }
}
</style>
