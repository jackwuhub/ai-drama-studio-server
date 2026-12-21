<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref } from 'vue'
import type { Generation } from '../../api/types'
import { formatBusinessNumber, formatBusinessPercent } from '../../shared/business-number.ts'

const props = defineProps<{ task: Generation }>()
const activeStatuses = new Set(['reserved', 'submitting', 'queued', 'pending', 'running', 'processing', 'in_progress', 'submit_unknown', 'settlement_pending'])
const active = computed(() => activeStatuses.has(props.task.status))
const resultReady = computed(() => !['failed', 'expired'].includes(props.task.status) &&
  (props.task.status === 'succeeded' || props.task.status === 'settlement_pending' || props.task.result_state === 'available'))
const label = computed(() => {
  const task = props.task
  if (task.status === 'failed') return '生成失败'
  if (task.status === 'expired') return '任务已过期'
  if (task.status === 'settlement_pending') return '生成完成，结算确认中'
  if (resultReady.value) return '生成完成'
  if (!active.value) return '进度暂不可用'
  if (task.status === 'submit_unknown') return '提交待确认'
  if (task.status === 'submitting') return '正在提交'
  if (task.progress?.stage === 'reconciling') return '结果已获取，正在确认结算'
  if (task.progress?.stage === 'fetching_result') return '正在获取结果'
  if (task.progress?.stage === 'queued' || task.status === 'queued' || task.status === 'reserved') return '排队中'
  return '生成中'
})
const percent = computed(() => {
  if (resultReady.value) return 100
  if (!active.value) return undefined
  if (props.task.status === 'submit_unknown' || props.task.progress?.stage === 'reconciling') return undefined
  const value = props.task.progress?.percent
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 && value <= 100 ? value : undefined
})
const showBar = computed(() => active.value || resultReady.value)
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
  <div class="generation-progress" :class="{ failed: task.status === 'failed' }">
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
