<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { AimOutlined, MinusOutlined, PlusOutlined, UserOutlined } from '@ant-design/icons-vue'
import { CARD_HEIGHT, CARD_WIDTH, MAX_SCALE, MIN_SCALE, fitReferralView, layoutReferralMap, zoomReferralView, type createReferralMap } from './referral-map'
import type { ReferralTreeNode } from './referral-tree'

const props = defineProps<{
  graph: ReturnType<typeof createReferralMap>
  busy: boolean
  error: boolean
  hasMore: boolean
  complete: boolean
  formatTime: (value: string) => string
  readRechargedPoints: (id: string, signal: AbortSignal) => Promise<string | undefined>
}>()
const emit = defineEmits<{
  toggle: [node: ReferralTreeNode]
  'read-page': [node: ReferralTreeNode]
  'open-user': [id: string]
  'load-more': []
}>()

const roots = computed(() => [...props.graph.nodes.values()].filter(node => !props.graph.parents.has(node.id)))
const layout = computed(() => layoutReferralMap(roots.value, true))
const viewport = ref<HTMLElement>()
const view = ref({ x: 0, y: 0, scale: 1 })
const selectedId = ref('')
const selected = computed(() => props.graph.nodes.get(selectedId.value))
const upstream = computed(() => props.graph.nodes.get(props.graph.parents.get(selectedId.value) ?? ''))
const recharge = ref<{ loading: boolean; points?: string; error?: string }>({ loading: false })
const rechargeRetry = ref(0)
watch([selectedId, rechargeRetry], async ([id], _, onCleanup) => {
  recharge.value = { loading: !!id }
  if (!id) return
  const request = new AbortController()
  onCleanup(() => request.abort())
  try {
    const points = await props.readRechargedPoints(id, request.signal)
    if (!request.signal.aborted) recharge.value = { loading: false, points }
  } catch (error) {
    if (!request.signal.aborted) recharge.value = { loading: false, error: error instanceof Error ? error.message || '读取失败' : '读取失败' }
  }
})
const pointers = new Map<number, { x: number; y: number }>()
const dragging = ref(false)
let resize: ResizeObserver | undefined
let positioned = false
let anchorId = ''

function fit(readable = false) {
  const el = viewport.value
  if (!el?.clientWidth || !el.clientHeight || !layout.value.nodes.length) return
  view.value = fitReferralView(layout.value, el.clientWidth, el.clientHeight, readable)
  anchorId = ''
  positioned = true
}
onMounted(() => {
  fit(true)
  if (viewport.value && typeof ResizeObserver === 'function') {
    resize = new ResizeObserver(() => { if (!positioned) fit(true) })
    resize.observe(viewport.value)
  }
})
onBeforeUnmount(() => resize?.disconnect())

watch(layout, (next, previous) => {
  if (!positioned) { fit(true); return }
  // Growing or folding a branch must not move the card the operator is using.
  if (!anchorId) return
  const before = previous.nodes.find(({ node }) => node.id === anchorId)
  const after = next.nodes.find(({ node }) => node.id === anchorId)
  if (before && after) pan((before.x - after.x) * view.value.scale, (before.y - after.y) * view.value.scale)
})

function toggle(node: ReferralTreeNode) {
  anchorId = node.id
  emit('toggle', node)
}
function readPage(node: ReferralTreeNode) {
  anchorId = node.id
  emit('read-page', node)
}
function pan(dx: number, dy: number) {
  view.value = { ...view.value, x: view.value.x + dx, y: view.value.y + dy }
}
function zoom(next: number, x = (viewport.value?.clientWidth ?? 0) / 2, y = (viewport.value?.clientHeight ?? 0) / 2) {
  anchorId = ''
  view.value = zoomReferralView(view.value, next, x, y)
}
function onWheel(event: WheelEvent) {
  if (!layout.value.nodes.length) return
  const bounds = viewport.value!.getBoundingClientRect()
  const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? bounds.height : 1
  zoom(view.value.scale * Math.exp(-event.deltaY * unit * .002), event.clientX - bounds.left, event.clientY - bounds.top)
}
function startPan(event: PointerEvent) {
  if (!layout.value.nodes.length || event.button !== 0 || (event.target as Element).closest('button')) return
  if (pointers.size >= 2 || (pointers.size && event.pointerType !== 'touch')) return
  viewport.value!.setPointerCapture(event.pointerId)
  pointers.set(event.pointerId, { x: event.clientX, y: event.clientY })
  anchorId = ''
  dragging.value = true
}
function movePan(event: PointerEvent) {
  const previous = pointers.get(event.pointerId)
  if (!previous) return
  const next = { x: event.clientX, y: event.clientY }
  const other = [...pointers].find(([id]) => id !== event.pointerId)?.[1]
  if (other) {
    const bounds = viewport.value!.getBoundingClientRect()
    const distance = Math.hypot(previous.x - other.x, previous.y - other.y)
    if (distance > 0) zoom(view.value.scale * Math.hypot(next.x - other.x, next.y - other.y) / distance,
      (previous.x + other.x) / 2 - bounds.left, (previous.y + other.y) / 2 - bounds.top)
    pan((next.x - previous.x) / 2, (next.y - previous.y) / 2)
  } else {
    pan(next.x - previous.x, next.y - previous.y)
  }
  pointers.set(event.pointerId, next)
}
function endPan(event: PointerEvent) {
  pointers.delete(event.pointerId)
  dragging.value = pointers.size > 0
}
function onKey(event: KeyboardEvent) {
  if (!layout.value.nodes.length || event.metaKey || event.ctrlKey || event.altKey) return
  switch (event.key) {
    case '+': case '=': zoom(view.value.scale * 1.25); break
    case '-': zoom(view.value.scale / 1.25); break
    case '0': fit(); break
    case 'ArrowLeft': anchorId = ''; pan(72, 0); break
    case 'ArrowRight': anchorId = ''; pan(-72, 0); break
    case 'ArrowUp': anchorId = ''; pan(0, 72); break
    case 'ArrowDown': anchorId = ''; pan(0, -72); break
    default: return
  }
  event.preventDefault()
}
function revealFocusedNode(event: FocusEvent) {
  const target = event.target as HTMLElement
  if (!target.matches(':focus-visible')) return
  const card = target.closest('.map-node')
  if (!card || !viewport.value) return
  const bounds = viewport.value.getBoundingClientRect(), rect = card.getBoundingClientRect()
  const dx = rect.left < bounds.left || rect.right > bounds.right ? (bounds.left + bounds.right - rect.left - rect.right) / 2 : 0
  const dy = rect.top < bounds.top || rect.bottom > bounds.bottom ? (bounds.top + bounds.bottom - rect.top - rect.bottom) / 2 : 0
  if (dx || dy) pan(dx, dy)
}

function canToggle(node: ReferralTreeNode) {
  return node.children.length > 0 || (!props.complete && (!node.loaded || !!node.cursor))
}
function hasBranchAction(node: ReferralTreeNode) {
  return node.expanded && (node.loading || (!props.complete && (!!node.error || !node.loaded || !!node.cursor)))
}
</script>

<template>
  <a-card class="map" title="邀请关系思维导图">
    <div class="map-toolbar" data-workspace-reveal="content" role="group" aria-label="画布控件">
      <span class="map-count" aria-live="polite">已加载 {{ graph.nodes.size }} 个账号</span>
      <span class="map-hint">拖动画布平移 · 滚轮或双指缩放 · 点击账号查看详情</span>
      <a-button v-if="hasMore" :loading="busy" @click="emit('load-more')">加载更多关系</a-button>
      <a-space :size="6" class="map-controls">
        <a-button aria-label="缩小画布" title="缩小画布" :disabled="!layout.nodes.length || view.scale <= MIN_SCALE" @click="zoom(view.scale / 1.25)"><template #icon><MinusOutlined /></template></a-button>
        <span class="map-scale" aria-label="当前缩放比例">{{ Math.round(view.scale * 100) }}%</span>
        <a-button aria-label="放大画布" title="放大画布" :disabled="!layout.nodes.length || view.scale >= MAX_SCALE" @click="zoom(view.scale * 1.25)"><template #icon><PlusOutlined /></template></a-button>
        <a-button :disabled="!layout.nodes.length" @click="fit()"><template #icon><AimOutlined /></template>适应画布</a-button>
      </a-space>
    </div>

    <div ref="viewport" class="map-viewport" data-workspace-reveal="content" :class="{ 'is-dragging': dragging }" tabindex="0" role="region"
      aria-label="关系画布：方向键平移，加号或减号缩放，数字 0 适应画布" :aria-busy="busy"
      @wheel.prevent="onWheel" @pointerdown="startPan" @pointermove="movePan"
      @pointerup="endPan" @pointercancel="endPan" @lostpointercapture="endPan"
      @keydown.self="onKey" @focusin="revealFocusedNode">
      <div v-if="layout.nodes.length" class="map-world" :style="{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.scale})` }">
        <svg class="map-edges" :width="layout.width" :height="layout.height" aria-hidden="true" focusable="false">
          <path v-for="edge in layout.edges" :key="edge.id" :d="edge.path" :style="{ '--branch-color': `var(--pro-data-${edge.color + 1})` }" />
        </svg>
        <div v-if="layout.platform" class="map-node map-platform"
          :style="{ left: `${layout.platform.x - CARD_WIDTH / 2}px`, top: `${layout.platform.y}px`, width: `${CARD_WIDTH}px`, height: `${CARD_HEIGHT}px` }">
          <img class="pro-logo" src="/brand/yuchuang.webp" width="28" height="28" alt="" />
          <div><strong>禹创工坊</strong><div class="map-platform-label">平台根节点</div></div>
        </div>
        <article v-for="{ node, x, y, root, color } in layout.nodes" :key="node.id" class="map-node" :class="{ 'is-root': root }"
          :style="{ left: `${x - CARD_WIDTH / 2}px`, top: `${y}px`, width: `${CARD_WIDTH}px`, height: `${CARD_HEIGHT}px`, '--branch-color': `var(--pro-data-${color + 1})` }">
          <div class="node-head">
            <button type="button" class="node-account" :title="node.account" :aria-label="`查看账号 ${node.account} 的详情`" @click="selectedId = node.id">
              <UserOutlined aria-hidden="true" /><strong>{{ node.account }}</strong>
            </button>
            <a-button v-if="canToggle(node)" class="node-toggle" type="text" :aria-expanded="node.expanded"
              :title="node.expanded ? '折叠分支' : '展开分支'" :aria-label="`${node.expanded ? '折叠' : '展开'} ${node.account} 的下游`" @click="toggle(node)">
              <template #icon><MinusOutlined v-if="node.expanded" /><PlusOutlined v-else /></template>
            </a-button>
          </div>
          <div class="node-meta">
            <a-button v-if="hasBranchAction(node)" type="link" :loading="node.loading" :disabled="node.loading"
              :title="node.error || undefined" :aria-label="node.error ? `分支读取失败：${node.error}，点击重试` : undefined" @click="readPage(node)">{{ node.loading ? '读取中' : node.error ? '读取失败 · 重试' : '加载直属下游' }}</a-button>
            <span v-else-if="node.children.length">{{ complete || (node.loaded && !node.cursor) ? '直属下游' : '已加载下游' }} {{ node.children.length }}</span>
            <span v-else-if="complete || node.loaded">无直属下游</span>
            <span v-else>{{ root ? '当前视图起点' : '尚未读取下游' }}</span>
          </div>
        </article>
      </div>
      <div v-else class="map-empty" role="status">
        <a-spin v-if="busy" tip="正在读取邀请关系…" />
        <a-empty v-else :description="error ? '暂时无法显示邀请关系，请重新查询' : '暂无符合条件的邀请关系'" />
      </div>
    </div>
  </a-card>

  <a-modal :open="!!selected" title="账号详情" @cancel="selectedId = ''">
      <div v-if="selected" class="map-detail">
        <a-descriptions bordered :column="1">
          <a-descriptions-item label="账号">{{ selected.account }}</a-descriptions-item>
          <a-descriptions-item label="上游账号">{{ upstream?.account || '当前视图未显示' }}</a-descriptions-item>
          <a-descriptions-item v-if="selected.boundAt" label="绑定时间">{{ formatTime(selected.boundAt) }}</a-descriptions-item>
          <a-descriptions-item label="已加载直属下游">{{ selected.children.length }}</a-descriptions-item>
          <a-descriptions-item label="总充值积分（净额）">
            <span v-if="recharge.loading" role="status">正在读取…</span>
            <a-button v-else-if="recharge.error" type="link" :title="recharge.error" @click="rechargeRetry++">读取失败，重试</a-button>
            <span v-else>{{ recharge.points ?? '—' }}</span>
          </a-descriptions-item>
        </a-descriptions>
      </div>
      <template #footer><a-button v-if="selected" :disabled="busy" @click="emit('open-user', selected.id)">在用户管理中查看</a-button></template>
  </a-modal>
</template>

<style scoped>
.map { display: grid; grid-template-rows: auto minmax(0, 1fr); min-height: 0; min-width: 0; }
.map :deep(.ant-card-body) {
  display: grid;
  grid-template: "toolbar" auto "viewport" minmax(0, 1fr) / minmax(0, 1fr);
  row-gap: 16px;
  min-height: 0;
}
/* Ant Card's clearfix pseudo-elements must not create grid rows. */
.map :deep(.ant-card-body::before),
.map :deep(.ant-card-body::after) { display: none; }
.map-toolbar {
  grid-area: toolbar;
  display: flex; align-items: center; flex-wrap: wrap; gap: 6px 12px;
}
.map-count { font-weight: 600; }
.map-hint, .map-scale { color: var(--pro-muted); }
.map-controls { margin-inline-start: auto; }
.map-scale { display: inline-block; min-width: 4ch; text-align: center; font-variant-numeric: tabular-nums; }
.map-viewport {
  grid-area: viewport;
  position: relative; min-height: 0; overflow: clip; cursor: grab; touch-action: none; user-select: none;
  border: 1px solid var(--pro-line); border-radius: var(--material-inset-radius, 10px);
  background: radial-gradient(circle, var(--pro-line) 1px, transparent 1.2px) 0 0 / 20px 20px, var(--pro-page);
}
.map-viewport:focus-visible { outline: 2px solid var(--pro-primary); outline-offset: -2px; }
.map-viewport.is-dragging { cursor: grabbing; }
.map-world { position: absolute; inset: 0 auto auto 0; transform-origin: 0 0; }
.map-edges { position: absolute; inset: 0 auto auto 0; pointer-events: none; overflow: visible; }
.map-edges path { fill: none; stroke: var(--branch-color); stroke-width: 2; }
.map-node {
  position: absolute; display: grid; grid-template-rows: 1fr 26px; padding: 3px 8px 5px;
  border: 1px solid var(--pro-control-line); border-inline-start: 3px solid var(--branch-color); border-radius: 10px;
  background: var(--pro-surface); color: var(--pro-text); box-shadow: var(--pro-shadow);
}
.map-node.is-root { background: var(--pro-subtle); }
.map-node.map-platform {
  --branch-color: var(--pro-primary);
  display: flex; align-items: center; gap: 10px; padding-inline: 12px;
  background: var(--pro-tint);
}
.map-platform-label { color: var(--pro-muted); }
.node-head { display: flex; align-items: center; gap: 4px; min-width: 0; }
.node-account {
  display: flex; align-items: center; gap: 8px; min-width: 0; flex: 1; align-self: stretch;
  padding: 0 3px; border: 0; border-radius: 4px; background: transparent; color: inherit; font: inherit; text-align: start; cursor: pointer;
}
.node-account strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.node-account > :first-child { flex: none; color: var(--branch-color); }
.node-account:hover { color: var(--pro-primary); }
.node-account:focus-visible { outline: 2px solid var(--pro-primary); }
.node-toggle { flex: none; }
.node-meta { display: flex; align-items: center; padding-inline: 3px; color: var(--pro-muted); }
.node-meta :deep(.ant-btn-link) { padding-inline: 0; }
.map-empty { position: absolute; inset: 0; display: grid; place-content: center; cursor: default; }
.map-detail { display: grid; gap: 14px; overflow-wrap: anywhere; }
.map-detail > .ant-btn { justify-self: start; }
@container referral-panel (max-width: 630px) {
  .map-hint { display: none; }
}
</style>
