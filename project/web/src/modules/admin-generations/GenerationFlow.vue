<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, shallowRef, useId, watch } from 'vue'
import { generationStatusLabel, taskDeliveryLabel, taskSettlementLabel } from '../generations/status.ts'
import type { AdminOverviewQueue } from '../../api/types.ts'
import { count, validCount } from '../admin-overview/presentation.ts'

const props = defineProps<{ queue?: FlowQueue | null }>()
const liveCounters = {
  platform_queued: 'platform_queued', submitting: 'flow_submitting', running: 'flow_running', submit_unknown: 'flow_submit_unknown',
  settling: 'flow_settling', failed: 'flow_failed',
} as const satisfies Record<string, keyof AdminOverviewQueue>
const failureCounters = {
  platform_queued: 'flow_failed_from_platform_queued',
  submitting: 'flow_failed_from_submitting', running: 'flow_failed_from_running',
  submit_unknown: 'flow_failed_from_submit_unknown',
} as const satisfies Partial<Record<Node['id'], keyof AdminOverviewQueue>>
type LiveNode = keyof typeof liveCounters
type FailureSource = keyof typeof failureCounters
type FlowQueue = Pick<AdminOverviewQueue, (typeof liveCounters)[LiveNode] | (typeof failureCounters)[FailureSource]>
const liveNodes = Object.keys(liveCounters) as LiveNode[]
const rising = shallowRef(new Set<LiveNode>())
watch(() => liveNodes.map(id => props.queue?.[liveCounters[id]]), (current, previous, onCleanup) => {
  const increased = new Set(liveNodes.filter((_, index) => {
    const before = previous[index]
    const after = current[index]
    return validCount(before) && validCount(after) && after > before
  }))
  rising.value = increased
  if (increased.size === 0) return
  const timer = setTimeout(() => { rising.value = new Set() }, 800)
  onCleanup(() => clearTimeout(timer))
})
function isLiveNode(id: Node['id']): id is LiveNode {
  return Object.hasOwn(liveCounters, id)
}
function countIsRising(id: Node['id']) {
  return isLiveNode(id) && rising.value.has(id)
}
function queueCount(key: keyof FlowQueue) {
  const value = props.queue?.[key]
  return validCount(value) ? value : 0
}
function nodeCount(id: Node['id']) {
  return isLiveNode(id) ? queueCount(liveCounters[id]) : 0
}
function showsCount(id: Node['id']) {
  return isLiveNode(id) && (id !== 'failed' || nodeCount(id) > 0)
}

const uid = useId()
const hasPlatformQueue = computed(() => validCount(props.queue?.platform_queued))
const layouts = computed(() => [
  { key: 'wide', box: hasPlatformQueue.value ? '0 -82 870 332' : '0 0 870 250' },
  { key: 'compact', box: hasPlatformQueue.value ? '0 -89 324 403' : '0 0 324 314' },
] as const)

type Point = readonly [number, number]
type Tone = 'warning' | 'danger' | 'handoff'
type Node = { id: LiveNode | 'start' | 'evidence' | 'delivered' | 'settled'; label: string; wide: Point; compact: Point; tone?: Tone; note: string }
const nodes: Node[] = [
  { id: 'start', label: '发起任务', wide: [58, 31], compact: [45, 29], note: '系统创建任务记录，不代表上游已经受理。' },
  { id: 'platform_queued', label: '平台排队', wide: [172, -54], compact: [156, -64], note: '平台已接收但尚未向上游发送，不预占、不扣费；与上游排队不同。' },
  { id: 'submitting', label: generationStatusLabel('submitting'), wide: [292, 31], compact: [158, 29], note: '任务已创建，正在准备、向上游提交或等待开始回传。' },
  { id: 'running', label: generationStatusLabel('running'), wide: [526, 31], compact: [268, 102], note: '文本流已开始向下游转发，尚未完整交付；异步任务已被上游受理，包含上游排队、生成和查单。' },
  { id: 'evidence', label: '结果／用量', wide: [643, 31], compact: [158, 183], tone: 'handoff', note: '系统已保存上游返回的结果或用量证据；仅拿到受理编号不算，也不代表已经入账。' },
  { id: 'delivered', label: taskDeliveryLabel('delivered'), wide: [810, 31], compact: [277, 183], note: '结果已可交付或任务已标记为交付完成，不必等待账务结算。' },
  { id: 'submit_unknown', label: generationStatusLabel('submit_unknown'), wide: [292, 124], compact: [45, 102], tone: 'warning', note: '例如提交超时或响应不完整，无法确认上游是否受理或拿到有效结果。系统只查原单，不重复提交。' },
  { id: 'failed', label: generationStatusLabel('failed'), wide: [409, 82], compact: [158, 102], tone: 'danger', note: '例如上游明确拒绝、生成失败，或无法确认结果后任务已关闭。具体原因见任务详情。' },
  { id: 'settling', label: taskSettlementLabel({ settlement_status: 'processing' }), wide: [410, 194], compact: [162, 259], tone: 'warning', note: '账务待办总数，包括尚未核算、等上游账单、核实用量或待入账。' },
  { id: 'settled', label: taskSettlementLabel({ settlement_status: 'settled' }), wide: [142, 194], compact: [41, 259], note: '账务已入账，或任务已确认无需结算且没有预占。显示已结算不一定代表扣了费。' },
]
const label = new Map(nodes.map(node => [node.id, node.label]))
type Edge = { id: string; from: Node['id']; to: Node['id']; wide: string; compact: string; tone?: Tone; note?: string;
  caption?: { text: string; compactText?: string; wide: Point; compact: Point } }
const edges: Edge[] = [
  { id: 'start-direct', from: 'start', to: 'submitting', wide: 'M69 31 H279', compact: 'M56 29 H145', caption: { text: '转发请求', wide: [174, 22], compact: [101, 21] } },
  { id: 'start-queue', from: 'start', to: 'platform_queued', wide: 'M58 19 V-46 Q58 -54 66 -54 H159', compact: 'M45 17 V-56 Q45 -64 53 -64 H143', note: '异步任务先入平台队列' },
  { id: 'queue-submit', from: 'platform_queued', to: 'submitting', wide: 'M183 -54 H284 Q292 -54 292 -46 V18', compact: 'M166 -59 H197 Q205 -59 205 -51 V5 Q205 14 196 14 H175 L167 21', note: '核对权限和额度后首次发送' },
  { id: 'queue-failed', from: 'platform_queued', to: 'failed', wide: 'M182 -59 H449 Q457 -59 457 -51 V65 Q457 76 446 76 H421', compact: 'M167 -67 H306 Q314 -67 314 -59 V63 Q314 72 305 72 H225 Q217 72 212 79 L170 98', tone: 'danger', note: '排队超时或派发前条件失效，未向上游发送' },
  { id: 'submit-direct', from: 'submitting', to: 'running', wide: 'M303 31 H513', compact: 'M169 29 H261 Q268 29 268 36 V89', caption: { text: '受理／开始回传', wide: [408, 22], compact: [222, 21] } },
  { id: 'run-result', from: 'running', to: 'evidence', wide: 'M537 31 H630', compact: 'M258 106 H232 Q224 106 224 114 V152 Q224 160 216 160 H173 Q166 160 163 171', caption: { text: '保存结果', wide: [583, 22], compact: [253, 160] } },
  { id: 'result-delivery', from: 'evidence', to: 'delivered', wide: 'M654 31 H797', compact: 'M169 183 H264', note: '交付不等待入账，流文本边接收边返回' },
  { id: 'submit-review', from: 'submitting', to: 'submit_unknown', wide: 'M282 36 H246 Q238 36 238 44 V116 Q238 124 246 124 H279', compact: 'M148 35 L87 84 Q82 89 75 91 L57 97', tone: 'warning', caption: { text: '受理不明', wide: [203, 87], compact: [97, 75] } },
  { id: 'review-result', from: 'submit_unknown', to: 'evidence', wide: 'M303 124 H334 Q340 124 344 130 L350 137 H588 Q597 137 597 128 V47 Q597 39 605 39 H633', compact: 'M55 106 L93 121 V158 Q93 164 101 164 H138 Q146 164 152 172', caption: { text: '查到原单结果', wide: [480, 129], compact: [79, 181] } },
  { id: 'submit-failed', from: 'submitting', to: 'failed', wide: 'M302 36 L399 73', compact: 'M168 35 L192 52 V76 L168 94', tone: 'danger', note: '提交失败' },
  { id: 'run-failed', from: 'running', to: 'failed', wide: 'M516 36 L419 73', compact: 'M257 102 H171', tone: 'danger', note: '处理失败' },
  { id: 'review-failed', from: 'submit_unknown', to: 'failed', wide: 'M302 119 L397 86', compact: 'M56 102 H145', tone: 'danger', note: '核查未果' },
  { id: 'async-handoff', from: 'evidence', to: 'settling', wide: 'M654 36 H669 Q678 36 678 45 V186 Q678 194 670 194 H423', compact: 'M168 189 H196 Q205 189 205 198 V242 Q205 259 192 259 H175', tone: 'handoff', note: '证据异步交给计费，不阻塞交付', caption: { text: '异步交接证据', compactText: '证据交接', wide: [545, 184], compact: [239, 230] } },
  { id: 'settling-settled', from: 'settling', to: 'settled', wide: 'M399 194 H155', compact: 'M151 259 H54', caption: { text: '结算完成', wide: [277, 211], compact: [102, 276] } },
]

// Show the next step from each occupied queue, not the path into that queue.
const activeNodes = computed(() => hasPlatformQueue.value ? nodes : nodes.filter(node => node.id !== 'platform_queued'))
const activeEdges = computed(() => hasPlatformQueue.value ? edges : edges.filter(edge => edge.from !== 'platform_queued' && edge.to !== 'platform_queued'))
const nextEdges = new Set(['queue-submit', 'submit-direct', 'run-result', 'review-result', 'settling-settled'])
function edgeHasLight(edge: Edge) {
  if (edge.to === 'failed' && Object.hasOwn(failureCounters, edge.from)) {
    return queueCount(failureCounters[edge.from as FailureSource]) > 0
  }
  return nextEdges.has(edge.id) && nodeCount(edge.from) > 0
}

type Trigger = { node: Node; element: SVGGElement }
const hovered = shallowRef<Trigger>()
const focused = shallowRef<Trigger>()
const active = computed(() => hovered.value ?? focused.value)
const position = shallowRef<{ left: string; top?: string; bottom?: string }>()

function positionHelp() {
  const box = active.value?.element.querySelector('.node-marker')?.getBoundingClientRect()
  if (!box?.width || box.bottom < 0 || box.top > window.innerHeight) {
    position.value = undefined
    return
  }
  const half = Math.min(140, (window.innerWidth - 24) / 2)
  const x = Math.min(window.innerWidth - half - 12, Math.max(half + 12, box.left + box.width / 2))
  position.value = box.top > window.innerHeight / 2
    ? { left: `${x}px`, bottom: `${window.innerHeight - box.top + 8}px` }
    : { left: `${x}px`, top: `${box.bottom + 8}px` }
}

function setHelp(kind: 'hover' | 'focus', node: Node, event: Event, show: boolean) {
  const source = kind === 'hover' ? hovered : focused
  const element = event.currentTarget as SVGGElement
  if (show) source.value = { node, element }
  else if (source.value?.element === element) source.value = undefined
  positionHelp()
}

function dismissHelp(event: KeyboardEvent) {
  if (event.key !== 'Escape' || !active.value) return
  hovered.value = undefined
  focused.value = undefined
  position.value = undefined
}

onMounted(() => {
  window.addEventListener('resize', positionHelp)
  window.addEventListener('scroll', positionHelp, { capture: true, passive: true })
  window.addEventListener('keydown', dismissHelp)
})
onBeforeUnmount(() => {
  window.removeEventListener('resize', positionHelp)
  window.removeEventListener('scroll', positionHelp, true)
  window.removeEventListener('keydown', dismissHelp)
})
</script>

<template>
  <section class="flow operator-glass-flow" aria-label="任务流转说明">
    <header class="flow-header" data-workspace-reveal="content">
      <h3>任务流转</h3>
      <span>当前任务数 · 每 5 秒刷新 · 失败仅统计最近 5 秒新增</span>
    </header>
    <div class="flow-rail" data-workspace-reveal="content" role="region" aria-label="任务流转图" :aria-describedby="`${uid}-desc`">
      <p :id="`${uid}-desc`" class="sr-only">除失败外，节点数字是当前任务数。有任务的节点会点亮通往下一步的常规连线，表示当前有任务等待推进，不代表已到达下一步。失败只统计最近 5 秒内新失败或关闭的任务，仅有对应来源记录的失败连线会亮。数字增加时短暂高亮。文本流首次向下游成功转发即进入处理中；异步任务从上游受理起进入处理中，包含上游排队。平台排队未向上游发送。预占是账务动作，不是任务状态。提交待确认只查原单。结果交付不等待扣费；结果和用量证据通过虚线异步交给结算。等待账单、核实用量和尚未入账也归入结算中，原因见任务详情。</p>
      <svg v-for="layout in layouts" :key="layout.key" :class="`flow-${layout.key}`" :viewBox="layout.box" role="group" aria-label="生成交付与异步计费">
        <defs><marker :id="`${uid}-${layout.key}`" viewBox="0 0 6 6" refX="5" refY="3" markerWidth="6" markerHeight="6" orient="auto"><path class="arrow-tip" d="M1 1 L5 3 L1 5" /></marker></defs>
        <g v-for="edge in activeEdges" :key="edge.id" :data-edge="edge.id" :data-tone="edge.tone">
          <title>{{ label.get(edge.from) }} → {{ label.get(edge.to) }}：{{ edge.note ?? edge.caption?.text }}</title>
          <path :d="edge[layout.key]" fill="none" class="branch-line" :marker-end="`url(#${uid}-${layout.key})`" />
          <path v-if="edgeHasLight(edge)" :d="edge[layout.key]" fill="none"
            class="branch-light" pathLength="100" aria-hidden="true" />
          <text v-if="edge.caption" class="edge-caption" :x="edge.caption[layout.key][0]" :y="edge.caption[layout.key][1]">{{ layout.key === 'compact' ? edge.caption.compactText ?? edge.caption.text : edge.caption.text }}</text>
        </g>
          <g v-for="node in activeNodes" :key="node.id" :data-node="node.id" :data-tone="node.tone" class="flow-node" :transform="`translate(${node[layout.key].join(' ')})`"
            @pointerenter="setHelp('hover', node, $event, true)" @pointerleave="setHelp('hover', node, $event, false)"
            @mousedown.prevent
            @focus="setHelp('focus', node, $event, true)" @blur="setHelp('focus', node, $event, false)"
            tabindex="0" role="img" :aria-label="showsCount(node.id) ? `${node.label}：${count(nodeCount(node.id))}` : node.label" :aria-describedby="`${uid}-${layout.key}-${node.id}`">
            <desc :id="`${uid}-${layout.key}-${node.id}`">{{ node.note }}</desc>
            <rect class="node-hit" :x="-Math.max(19, node.label.length * 6.8)" y="-12" :width="2 * Math.max(19, node.label.length * 6.8)" height="57" />
            <circle class="node-marker" r="10.5" />
            <path v-if="node.tone === 'handoff' || node.id === 'start'" class="node-core" d="M0 -3 L3 0 L0 3 L-3 0 Z" />
            <circle v-else class="node-core" r="2.5" />
            <text class="node-label" y="24">{{ node.label }}</text>
            <text v-if="showsCount(node.id)" :key="nodeCount(node.id)" class="node-count" :class="{ 'node-count-rise': countIsRising(node.id) }" y="41">{{ count(nodeCount(node.id)) }}</text>
          </g>
      </svg>
    </div>
    <Teleport to="body">
      <div v-if="active && position" class="flow-tooltip" :style="position" aria-hidden="true">
        <strong>{{ active.node.label }}</strong>
        <span>{{ active.node.note }}</span>
      </div>
    </Teleport>
  </section>
</template>

<style scoped>
.flow { --flow-ink: var(--pro-primary); container: task-flow / inline-size; min-width: 0; padding: 14px; border: 1px solid var(--pro-line); border-radius: 14px; background: var(--pro-surface); }
.flow-header { display: flex; align-items: baseline; flex-wrap: wrap; gap: 2px 10px; margin-bottom: 6px; }
.flow-header h3 { margin: 0; color: var(--pro-text); font-size: 14px; font-weight: 650; }
.flow-header span { color: var(--pro-muted); font-size: 11px; }
.flow-rail { min-width: 0; }
.sr-only { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); margin: 0; }
.flow-wide, .flow-compact { width: 100%; height: auto; margin-inline: auto; }
.flow-wide { display: block; max-width: 900px; }
.flow-compact { display: none; max-width: var(--flow-compact-max, 328px); }
[data-tone='warning'] { --flow-ink: var(--pro-warning-text); }
[data-tone='danger'] { --flow-ink: var(--pro-danger); }
.branch-line, .arrow-tip { fill: none; vector-effect: non-scaling-stroke; }
.branch-line { stroke: color-mix(in srgb, var(--flow-ink) 47%, var(--pro-line)); stroke-width: 1px; }
.arrow-tip { stroke: var(--pro-muted); stroke-width: 1px; }
[data-tone='handoff'] .branch-line { stroke: var(--pro-primary); stroke-dasharray: 3 3; }
.node-marker { fill: var(--pro-surface); stroke: color-mix(in srgb, var(--flow-ink) 68%, var(--pro-line)); stroke-width: 1px; }
.node-core { fill: var(--flow-ink); pointer-events: none; }
.node-hit { fill: transparent; }
.flow-node { cursor: help; }
.flow-node:hover .node-marker, .flow-node:focus-visible .node-marker { stroke: var(--flow-ink); stroke-width: 2px; }
.flow-tooltip { position: fixed; z-index: 1100; box-sizing: border-box; width: min(280px, calc(100vw - 24px)); transform: translateX(-50%); padding: 8px 12px; display: grid; gap: 3px; border: 1px solid var(--pro-line, #46546d); border-radius: 8px; background: var(--pro-surface, #182335); color: var(--pro-text, #f2f6ff); box-shadow: 0 4px 18px #0004; font-size: 13px; line-height: 1.45; pointer-events: none; }
.flow-node text, .edge-caption { fill: var(--pro-text); paint-order: stroke; stroke: var(--pro-surface); stroke-width: 3px; stroke-linejoin: round; font-size: 13px; }
.flow-node text { text-anchor: middle; }
.flow-node .node-count { font-size: 12px; font-weight: 650; font-variant-numeric: tabular-nums; }
.branch-light { display: none; }
@media (prefers-reduced-motion: no-preference) {
  .node-count-rise { animation: task-count-rise 700ms ease-out; }
  .branch-light { display: inline; stroke: var(--flow-ink); stroke-width: 2px; stroke-linecap: round; stroke-dasharray: 14 100; pointer-events: none; filter: drop-shadow(0 0 2px var(--flow-ink)); animation: task-flow-light 1.7s linear infinite; }
}
@keyframes task-flow-light { from { stroke-dashoffset: 14; } to { stroke-dashoffset: -100; } }
@keyframes task-count-rise {
  from { fill: var(--flow-ink); }
  to { fill: var(--pro-text); }
}
.edge-caption { fill: var(--pro-muted); font-size: 11px; text-anchor: middle; }
[data-tone='handoff'] .edge-caption { fill: var(--pro-primary); }
@container task-flow (width < 660px) { .flow-wide { display: none; } .flow-compact { display: block; } }
</style>
