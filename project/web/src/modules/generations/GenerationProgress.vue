<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref } from 'vue'
import type { Generation } from '../../api/types'
import { formatBusinessNumber, formatBusinessPercent } from '../../shared/business-number.ts'
import { isCachingResult, taskDeliveryProgressLabel } from './status.ts'
import SmoothProgress from '../../components/SmoothProgress.vue'

const props = defineProps<{ task: Generation }>()
const activeStatuses = new Set(['reserved', 'submitting', 'queued', 'pending', 'running', 'processing', 'in_progress', 'submit_unknown', 'settlement_pending'])
const caching = computed(() => isCachingResult(props.task.progress))
const active = computed(() => !['failed', 'closed'].includes(props.task.delivery_status ?? '') &&
  (activeStatuses.has(props.task.status) || (props.task.status === 'succeeded' &&
    (caching.value || props.task.progress?.cache_required === true) && props.task.delivery_status !== 'unconfirmed')))
const resultReady = computed(() => {
  const task = props.task
  if (task.delivery_status) return task.delivery_status === 'delivered'
  if (['failed', 'expired'].includes(task.status)) return false
  if (task.result_state === 'available' || task.result_state === 'expired') return true
  if (caching.value || task.progress?.cache_required === true) return false
  // Legacy succeeded responses without result state predate the delivery projection.
  return task.status === 'succeeded' && (!task.result_state || task.type === 'text')
})
const label = computed(() => taskDeliveryProgressLabel(props.task, resultReady.value))
const percent = computed(() => {
  if (resultReady.value) return 100
  if (!active.value) return undefined
  const { delivery_status: delivery, status, progress } = props.task
  if (delivery === 'unconfirmed' || status === 'submit_unknown' || progress?.stage === 'reconciling') return undefined
  const raw = progress?.percent
  if (typeof raw !== 'number' || !Number.isFinite(raw) || raw < 0 || raw > 100) return undefined
  if (caching.value) {
    // Only the new caching stage reports download bytes. Reserve 100% for delivery;
    // the public formatter rounds to two decimals, so cap before formatting.
    return progress?.stage === 'caching_result' ? Math.min(99.99, 50 + raw / 2) : undefined
  }
  if (status === 'settlement_pending') return undefined
  return progress?.cache_required === true ? raw / 2 : raw
})
const showBar = computed(() => (active.value || resultReady.value))
const now = ref(Date.now())
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => { timer = setInterval(() => { if (active.value) now.value = Date.now() }, 1000) })
onScopeDispose(() => { if (timer !== undefined) clearInterval(timer) })
const elapsed = computed(() => {
  if (!active.value || resultReady.value) return ''
  const start = Date.parse(props.task.created_at)
  if (!Number.isFinite(start) || start > now.value) return ''
  const seconds = Math.floor((now.value - start) / 1000)
  if (seconds < 60) return `已等待 ${formatBusinessNumber(seconds)} 秒`
  if (seconds < 3600) return `已等待 ${formatBusinessNumber(Math.floor(seconds / 60))} 分 ${formatBusinessNumber(seconds % 60)} 秒`
  return `已等待 ${formatBusinessNumber(Math.floor(seconds / 3600))} 小时 ${formatBusinessNumber(Math.floor(seconds % 3600 / 60))} 分`
})
</script>

<template>
  <div class="generation-progress" :class="{ failed: task.delivery_status === 'failed' || (!task.delivery_status && task.status === 'failed') }">
    <div class="progress-label"><span>{{ label }}</span><span v-if="percent !== undefined">{{ formatBusinessPercent(percent) }}</span></div>
    <SmoothProgress v-if="showBar" class="progress-bar" :percent="percent" :label="label" />
    <div v-if="elapsed" class="muted progress-elapsed">{{ elapsed }}</div>
  </div>
</template>

<style scoped>
.generation-progress { min-width: 0; }
.progress-label { display: flex; justify-content: space-between; gap: 8px; font-size: 13px; overflow-wrap: anywhere; }
.progress-bar { margin-top: 6px; }
.progress-elapsed { margin-top: 4px; font-size: 12px; font-variant-numeric: tabular-nums; }
.failed .progress-label { color: var(--pro-danger, #cf1322); }
</style>
