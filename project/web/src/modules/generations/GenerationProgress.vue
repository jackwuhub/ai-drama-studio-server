<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref } from 'vue'
import type { Generation } from '../../api/types'
import { formatBusinessNumber, formatBusinessPercent } from '../../shared/business-number.ts'
import { asyncTextDelivered, taskDeliveryProgressLabel } from './status.ts'

const props = defineProps<{ task: Generation }>()
const activeStatuses = new Set(['reserved', 'submitting', 'queued', 'platform_queued', 'pending', 'running', 'processing', 'in_progress', 'submit_unknown', 'settlement_pending'])
const active = computed(() => !['failed', 'closed'].includes(props.task.delivery_status ?? '') && activeStatuses.has(props.task.status))
const resultReady = computed(() => {
  const task = props.task
  if (task.status === 'platform_queued') return false
  if (task.async_text) return asyncTextDelivered(task)
  if (task.delivery_status) return task.delivery_status === 'delivered'
  if (['failed', 'expired'].includes(task.status)) return false
  if (task.result_state === 'available' || task.result_state === 'expired') return true
  // Legacy succeeded responses without result state predate the delivery projection.
  return task.status === 'succeeded' && (!task.result_state || task.type === 'text')
})
const label = computed(() => taskDeliveryProgressLabel(props.task, resultReady.value))
const percent = computed(() => {
  if (resultReady.value) return 100
  if (!active.value || props.task.status === 'platform_queued') return undefined
  if (props.task.delivery_status === 'unconfirmed' || props.task.status === 'submit_unknown' || props.task.status === 'settlement_pending' || props.task.progress?.stage === 'reconciling') return undefined
  const value = props.task.progress?.percent
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 && value <= 100 ? value : undefined
})
const showBar = computed(() => props.task.status !== 'platform_queued' && (active.value || resultReady.value))
const now = ref(Date.now())
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => { timer = setInterval(() => { if (active.value) now.value = Date.now() }, 1000) })
onScopeDispose(() => { if (timer !== undefined) clearInterval(timer) })
const elapsed = computed(() => {
  if (!active.value || resultReady.value) return ''
  const start = Date.parse(props.task.status === 'platform_queued' ? (props.task.queued_at ?? props.task.created_at) : props.task.created_at)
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
    <progress v-if="showBar" :value="percent" max="100" :aria-label="label" />
    <div v-if="elapsed" class="muted progress-elapsed">{{ elapsed }}</div>
  </div>
</template>

<style scoped>
.generation-progress { min-width: 0; }
.progress-label { display: flex; justify-content: space-between; gap: 8px; font-size: 13px; overflow-wrap: anywhere; }
progress { display: block; width: 100%; height: 7px; margin-top: 6px; accent-color: var(--pro-primary); }
.progress-elapsed { margin-top: 4px; font-size: 12px; font-variant-numeric: tabular-nums; }
.failed .progress-label { color: var(--pro-danger, #cf1322); }
</style>
